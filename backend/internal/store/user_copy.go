package store

import (
	"context"
	"fmt"
	"iter"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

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

// userRecordSource feeds records to COPY as they come, so that a copy needs little memory.
type userRecordSource struct {
	next    func() (models.UserRecord, error, bool)
	takenAt time.Time
	current models.UserRecord
	err     error
}

func (s *userRecordSource) Next() bool {
	r, err, ok := s.next()
	s.current, s.err = r, err
	return ok && err == nil
}

func (s *userRecordSource) Values() ([]any, error) {
	r := s.current
	return []any{s.takenAt, r.OwnerType, r.OwnerID, r.Kind, r.MediaType, r.TMDBID, r.Props}, nil
}

func (s *userRecordSource) Err() error { return s.err }

// SaveUserCopy stores a copy, all of it or nothing, and returns its number of records.
func (s *PostgresStore) SaveUserCopy(ctx context.Context, takenAt time.Time, records iter.Seq2[models.UserRecord, error]) (int, error) {
	next, stop := iter.Pull2(records)
	defer stop()
	source := &userRecordSource{next: next, takenAt: takenAt}
	var n int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO user_copies (taken_at, records) VALUES ($1, 0)`, takenAt); err != nil {
			return err
		}
		var err error
		n, err = tx.CopyFrom(ctx, pgx.Identifier{"user_copy_records"},
			[]string{"taken_at", "owner_type", "owner_id", "kind", "media_type", "tmdb_id", "props"},
			source)
		if source.err != nil {
			return source.err // Postgres only repeats its text
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE user_copies SET records = $2 WHERE taken_at = $1`, takenAt, n)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("save user copy: %w", err)
	}
	return int(n), nil
}

// DeleteUserCopies deletes the copies taken before the given time.
func (s *PostgresStore) DeleteUserCopies(ctx context.Context, before time.Time) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM user_copies WHERE taken_at < $1`, before); err != nil {
		return fmt.Errorf("delete old user copies: %w", err)
	}
	return nil
}

// ListUserCopies returns the copies, newest first.
func (s *PostgresStore) ListUserCopies(ctx context.Context) ([]models.UserCopy, error) {
	rows, err := s.pool.Query(ctx, `SELECT taken_at, records FROM user_copies ORDER BY taken_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list user copies: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.UserCopy])
}

// userCopyRows are the records of a copy that can be restored. Records of an anonymous
// session that has signed in since then go to its user. Users who no longer exist are left
// out, and so are the sessions that they had signed in from.
const userCopyRows = `
	FROM user_copy_records c
	LEFT JOIN anonymous_sessions a ON c.owner_type = 'Session' AND a.uuid = c.owner_id AND a.merged_at IS NOT NULL
	WHERE c.taken_at = $1
	  AND CASE c.owner_type WHEN 'User' THEN EXISTS (SELECT 1 FROM users u WHERE u.id = c.owner_id)
	                        ELSE a.uuid IS NULL OR a.user_id IS NOT NULL END`

// UserCopyTitles returns the titles that a copy needs.
func (s *PostgresStore) UserCopyTitles(ctx context.Context, takenAt time.Time) ([]models.TitleRef, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT c.media_type, c.tmdb_id`+userCopyRows+` AND c.kind <> 'PROFILE'`, takenAt)
	if err != nil {
		return nil, fmt.Errorf("titles of the user copy: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.TitleRef])
}

// LoadUserCopy returns the records of a copy one by one, oldest first.
func (s *PostgresStore) LoadUserCopy(ctx context.Context, takenAt time.Time) iter.Seq2[models.UserRecord, error] {
	return func(yield func(models.UserRecord, error) bool) {
		rows, err := s.pool.Query(ctx, `
			SELECT CASE WHEN a.user_id IS NULL THEN c.owner_type ELSE 'User' END,
			       COALESCE(a.user_id, c.owner_id), c.kind, c.media_type, c.tmdb_id, c.props`+userCopyRows+`
			ORDER BY COALESCE(c.props->>'updated_at', c.props->>'saved_at', c.props->>'dismissed_at'), c.owner_id`, takenAt)
		if err != nil {
			yield(models.UserRecord{}, fmt.Errorf("load user copy: %w", err))
			return
		}
		defer rows.Close()
		for rows.Next() {
			r, err := pgx.RowToStructByPos[models.UserRecord](rows)
			if !yield(r, err) || err != nil {
				return
			}
		}
		if err := rows.Err(); err != nil {
			yield(models.UserRecord{}, fmt.Errorf("load user copy: %w", err))
		}
	}
}
