package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// userCopyDays is how long a copy is kept. A lost graph must be noticed within this time.
const userCopyDays = 14

const userCopySchema = `
-- Dated copies of what only the graph knows about users
CREATE TABLE IF NOT EXISTS user_copies (
    taken_at TIMESTAMPTZ PRIMARY KEY,
    records  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS user_copy_records (
    taken_at   TIMESTAMPTZ NOT NULL REFERENCES user_copies(taken_at) ON DELETE CASCADE,
    owner_type TEXT   NOT NULL,
    owner_id   TEXT   NOT NULL,
    kind       TEXT   NOT NULL,
    media_type TEXT   NOT NULL,
    tmdb_id    BIGINT NOT NULL,
    props      JSONB  NOT NULL,
    PRIMARY KEY (taken_at, owner_type, owner_id, kind, media_type, tmdb_id)
);
`

// SaveUserCopy stores a copy and deletes those older than userCopyDays.
func (s *PostgresStore) SaveUserCopy(ctx context.Context, takenAt time.Time, records []models.UserRecord) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM user_copies WHERE taken_at < $1`, takenAt.AddDate(0, 0, -userCopyDays)); err != nil {
			return fmt.Errorf("delete old user copies: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_copies (taken_at, records) VALUES ($1, $2)`, takenAt, len(records)); err != nil {
			return fmt.Errorf("save user copy: %w", err)
		}
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"user_copy_records"},
			[]string{"taken_at", "owner_type", "owner_id", "kind", "media_type", "tmdb_id", "props"},
			pgx.CopyFromSlice(len(records), func(i int) ([]any, error) {
				r := records[i]
				return []any{takenAt, r.OwnerType, r.OwnerID, r.Kind, r.MediaType, r.TMDBID, r.Props}, nil
			}))
		if err != nil {
			return fmt.Errorf("save user copy records: %w", err)
		}
		return nil
	})
}

// ListUserCopies returns the copies, newest first.
func (s *PostgresStore) ListUserCopies(ctx context.Context) ([]models.UserCopy, error) {
	rows, err := s.pool.Query(ctx, `SELECT taken_at, records FROM user_copies ORDER BY taken_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list user copies: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.UserCopy])
}

// LoadUserCopy returns the records of a copy, oldest first. Records of an anonymous session
// that has signed in since then go to its user. Users who no longer exist are left out.
func (s *PostgresStore) LoadUserCopy(ctx context.Context, takenAt time.Time) ([]models.UserRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT CASE WHEN a.user_id IS NULL THEN c.owner_type ELSE 'User' END,
		       COALESCE(a.user_id, c.owner_id), c.kind, c.media_type, c.tmdb_id, c.props
		FROM user_copy_records c
		LEFT JOIN anonymous_sessions a ON c.owner_type = 'Session' AND a.uuid = c.owner_id AND a.merged_at IS NOT NULL
		WHERE c.taken_at = $1
		  AND (c.owner_type = 'Session' OR EXISTS (SELECT 1 FROM users u WHERE u.id = c.owner_id))
		ORDER BY COALESCE(c.props->>'updated_at', c.props->>'saved_at', c.props->>'dismissed_at'), c.owner_id`, takenAt)
	if err != nil {
		return nil, fmt.Errorf("load user copy: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.UserRecord])
}
