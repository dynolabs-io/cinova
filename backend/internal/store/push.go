package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/owner"
)

const pushSchema = `
CREATE TABLE IF NOT EXISTS push_devices (
    token           TEXT        PRIMARY KEY,
    owner_id        TEXT        NOT NULL,
    owner_type      TEXT        NOT NULL CHECK (owner_type IN ('User', 'Session')),
    platform        TEXT        NOT NULL,
    country         TEXT        NOT NULL,
    streaming       BOOLEAN     NOT NULL,
    recommendations BOOLEAN     NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_push_devices_owner ON push_devices (owner_id);

CREATE TABLE IF NOT EXISTS streaming_checks (
    tmdb_id    BIGINT      NOT NULL,
    country    TEXT        NOT NULL,
    last_seen  JSONB       NOT NULL,
    checked_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (tmdb_id, country)
);

CREATE TABLE IF NOT EXISTS push_alerts (
    id            BIGSERIAL   PRIMARY KEY,
    token         TEXT        NOT NULL REFERENCES push_devices(token) ON DELETE CASCADE,
    kind          TEXT        NOT NULL CHECK (kind IN ('streaming', 'recommendation')),
    tmdb_id       BIGINT      NOT NULL,
    title         TEXT        NOT NULL,
    provider_name TEXT        NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at       TIMESTAMPTZ,
    ticket_id     TEXT
);

CREATE INDEX IF NOT EXISTS idx_push_alerts_token   ON push_alerts (token, kind, created_at);
CREATE INDEX IF NOT EXISTS idx_push_alerts_pending ON push_alerts (created_at) WHERE sent_at IS NULL;
`

// SavePushDevice registers a device or updates its owner and settings. A token
// identifies one installed app, so it moves along when someone else signs in. The
// previous owner's alerts are dropped, also sent ones: those become pending again
// when they turn out to be undelivered. The error is owner.ErrGone if the owner is gone.
func (s *PostgresStore) SavePushDevice(ctx context.Context, d models.PushDevice) error {
	stored, err := s.pool.Exec(ctx, `
		WITH owner AS (`+owner.Lock[d.OwnerType]+`), dropped AS (
		    DELETE FROM push_alerts a
		    USING push_devices old, owner
		    WHERE a.token = $2 AND old.token = a.token AND old.owner_id <> owner.id
		)
		INSERT INTO push_devices (token, owner_id, owner_type, platform, country, streaming, recommendations)
		SELECT $2::text, id, $3::text, $4::text, $5::text, $6::boolean, $7::boolean FROM owner
		ON CONFLICT (token) DO UPDATE
		SET owner_id        = EXCLUDED.owner_id,
		    owner_type      = EXCLUDED.owner_type,
		    platform        = EXCLUDED.platform,
		    country         = EXCLUDED.country,
		    streaming       = EXCLUDED.streaming,
		    recommendations = EXCLUDED.recommendations,
		    updated_at      = now()
	`, d.OwnerID, d.Token, d.OwnerType, d.Platform, d.Country, d.Streaming, d.Recommendations)
	if err == nil && stored.RowsAffected() == 0 {
		return owner.ErrGone
	}
	return err
}

// DeleteOwnPushDevice removes a device, but only if it belongs to the given owner.
func (s *PostgresStore) DeleteOwnPushDevice(ctx context.Context, ownerID, token string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM push_devices WHERE token = $1 AND owner_id = $2`, token, ownerID)
	return err
}

// DeletePushDevice removes a device that no longer accepts notifications.
func (s *PostgresStore) DeletePushDevice(ctx context.Context, token string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM push_devices WHERE token = $1`, token)
	return err
}

// ListPushDevices returns every device that wants at least one kind of alert.
func (s *PostgresStore) ListPushDevices(ctx context.Context) ([]models.PushDevice, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT token, owner_id, owner_type, platform, country, streaming, recommendations
		FROM push_devices
		WHERE streaming OR recommendations
		ORDER BY created_at
	`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.PushDevice])
}

// GetStreamingCheck returns the last check of a movie in a country, or nil if there is none.
func (s *PostgresStore) GetStreamingCheck(ctx context.Context, tmdbID int64, country string) (*models.StreamingCheck, error) {
	c := &models.StreamingCheck{TMDBID: tmdbID, Country: country}
	err := s.pool.QueryRow(ctx, `
		SELECT last_seen, checked_at FROM streaming_checks WHERE tmdb_id = $1 AND country = $2
	`, tmdbID, country).Scan(&c.LastSeen, &c.CheckedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// SaveStreamingCheck stores a check together with the alerts it caused. Both or
// neither are saved: a check without its alerts would lose them for good.
func (s *PostgresStore) SaveStreamingCheck(ctx context.Context, c models.StreamingCheck, alerts []models.PushAlert) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO streaming_checks (tmdb_id, country, last_seen, checked_at)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (tmdb_id, country) DO UPDATE
			SET last_seen = EXCLUDED.last_seen, checked_at = EXCLUDED.checked_at
		`, c.TMDBID, c.Country, c.LastSeen, c.CheckedAt); err != nil {
			return err
		}
		for _, a := range alerts {
			if err := addPushAlert(ctx, tx, a); err != nil {
				return err
			}
		}
		return nil
	})
}

// AddPushAlert queues one alert.
func (s *PostgresStore) AddPushAlert(ctx context.Context, a models.PushAlert) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return addPushAlert(ctx, tx, a) })
}

// addPushAlert inserts nothing if the device was removed or changed hands in the meantime.
func addPushAlert(ctx context.Context, tx pgx.Tx, a models.PushAlert) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO push_alerts (token, kind, tmdb_id, title, provider_name)
		SELECT token, $2, $3, $4, $5 FROM push_devices WHERE token = $1 AND owner_id = $6
	`, a.Token, a.Kind, a.TMDBID, a.Title, a.ProviderName, a.OwnerID)
	return err
}

// PastRecommendations returns the movies already recommended to a device and when
// the last one was queued. The time is zero if there were none.
func (s *PostgresStore) PastRecommendations(ctx context.Context, token string) ([]int64, time.Time, error) {
	var ids []int64
	var last *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(array_agg(tmdb_id), '{}'), max(created_at)
		FROM push_alerts WHERE token = $1 AND kind = 'recommendation'
	`, token).Scan(&ids, &last)
	if err != nil || last == nil {
		return nil, time.Time{}, err
	}
	return ids, *last, nil
}

// PendingPushAlerts returns unsent alerts created after since, oldest first.
// Alerts of a kind that was switched off after they were queued are left out.
func (s *PostgresStore) PendingPushAlerts(ctx context.Context, since time.Time) ([]models.PushAlert, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.token, a.kind, a.tmdb_id, a.title, a.provider_name
		FROM push_alerts a
		JOIN push_devices d USING (token)
		WHERE a.sent_at IS NULL AND a.created_at > $1
		  AND CASE a.kind WHEN 'streaming' THEN d.streaming ELSE d.recommendations END
		ORDER BY a.id
	`, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.PushAlert])
}

// MarkPushAlertsSent records that the push service accepted these alerts.
func (s *PostgresStore) MarkPushAlertsSent(ctx context.Context, ids []int64, ticketID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE push_alerts SET sent_at = now(), ticket_id = $2 WHERE id = ANY($1)
	`, ids, ticketID)
	return err
}

// RequeuePushAlerts makes alerts pending again that were accepted but not delivered.
func (s *PostgresStore) RequeuePushAlerts(ctx context.Context, ticketIDs []string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE push_alerts SET sent_at = NULL, ticket_id = NULL WHERE ticket_id = ANY($1)
	`, ticketIDs)
	return err
}

// PrunePushAlerts deletes alerts created before the first time, and unsent ones
// created before the second. Nobody got those, so they must not count as sent.
func (s *PostgresStore) PrunePushAlerts(ctx context.Context, before, unsentBefore time.Time) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM push_alerts WHERE created_at < $1 OR (sent_at IS NULL AND created_at < $2)
	`, before, unsentBefore)
	return err
}
