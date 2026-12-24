package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
)

// PostgresStore wraps a pgxpool connection pool and provides Cinova-specific
// persistence operations for users, sessions, and refresh tokens.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore connects to PostgreSQL using the given DSN and verifies
// connectivity. It also runs schema migrations synchronously.
func NewPostgresStore(ctx context.Context, dsn string) (*PostgresStore, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("the address of the database is not valid (special characters in the password must be percent-encoded, a certificate must exist)") // err would quote the password
	}
	cfg.MaxConns = 20
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute
	// PostgreSQL would compile a query that looks expensive, which can take longer than to run it
	cfg.ConnConfig.RuntimeParams["jit"] = "off"
	cfg.ConnConfig.Tracer = telemetry.Queries{}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("pgx pool connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("pgx pool ping: %w", err)
	}

	s := &PostgresStore{pool: pool}
	if err := s.migrate(ctx); err != nil {
		return nil, fmt.Errorf("postgres migrate: %w", err)
	}
	telemetry.Pool(pool)
	return s, nil
}

// Close releases all database connections.
func (s *PostgresStore) Close() {
	s.pool.Close()
}

// Pool returns the underlying pgxpool.Pool for raw SQL execution.
func (s *PostgresStore) Pool() *pgxpool.Pool {
	return s.pool
}

// Ping checks database connectivity.
func (s *PostgresStore) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// newIndex creates an index if it is not there. CREATE INDEX IF NOT EXISTS locks the table in both
// cases: each start would wait for whoever writes to it, and all others would wait for the start.
func newIndex(name, columns string) string {
	return fmt.Sprintf(`
DO $$ BEGIN
    IF to_regclass('%[1]s') IS NULL THEN
        CREATE INDEX %[1]s ON %[2]s;
    END IF;
END $$;`, name, columns)
}

// newColumn adds a text column if it is not there, for the same reason, and then fills it.
func newColumn(table, column, fill string) string {
	return fmt.Sprintf(`
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = '%[1]s'::regclass AND attname = '%[2]s') THEN
        ALTER TABLE %[1]s ADD COLUMN %[2]s TEXT;
        %[3]s
    END IF;
END $$;`, table, column, fill)
}

// migrate applies idempotent DDL for the Cinova schema. It locks no table when nothing has to
// change, because other processes use them. If something has to change, it is in two transactions:
// tables that people use must not stay locked while the second one waits for a job that writes
// titles. The lock at the start of both makes processes that start together take turns.
func (s *PostgresStore) migrate(ctx context.Context) error {
	ddl := `
SELECT pg_advisory_xact_lock(811023740);

CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,
    email         TEXT UNIQUE NOT NULL,
    password_hash TEXT NOT NULL,
    display_name  TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS anonymous_sessions (
    uuid       TEXT PRIMARY KEY,
    device_id  TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    merged_at  TIMESTAMPTZ,
    user_id    TEXT REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS refresh_tokens (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL,
    session_id TEXT,
    token_hash TEXT UNIQUE NOT NULL,
    anonymous  BOOLEAN NOT NULL DEFAULT FALSE,
    issued_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS chat_messages (
    id         BIGSERIAL    PRIMARY KEY,
    user_id    TEXT,
    session_id TEXT         NOT NULL,
    role       TEXT         NOT NULL CHECK (role IN ('user', 'assistant')),
    content    TEXT         NOT NULL,
    created_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);
` + pushTables +
		// The token that was used to get this one
		newColumn("refresh_tokens", "replaces", "") +
		newIndex("idx_refresh_tokens_token_hash", "refresh_tokens (token_hash)") +
		newIndex("idx_refresh_tokens_user_id", "refresh_tokens (user_id)") +
		newIndex("idx_refresh_tokens_replaces", "refresh_tokens (replaces)") +
		newIndex("idx_anon_sessions_user_id", "anonymous_sessions (user_id)") +
		newIndex("idx_anon_sessions_device_id", "anonymous_sessions (device_id)") +
		// Conversations: rows written before conv_id existed form one conversation per owner.
		// Signed-in users have an empty session_id, so those rows fall back to the user ID.
		newColumn("chat_messages", "conv_id",
			`UPDATE chat_messages SET conv_id = COALESCE(NULLIF(session_id, ''), user_id, '');`) +
		newIndex("idx_chat_messages_session", "chat_messages (session_id, created_at)") +
		newIndex("idx_chat_messages_user", "chat_messages (user_id, created_at)") +
		newIndex("idx_chat_messages_conv", "chat_messages (conv_id, created_at)") +
		newIndex("idx_push_devices_owner", "push_devices (owner_id)") +
		newIndex("idx_push_alerts_token", "push_alerts (token, kind, created_at)") +
		newIndex("idx_push_alerts_pending", "push_alerts (created_at) WHERE sent_at IS NULL")
	if _, err := s.pool.Exec(ctx, ddl); err != nil {
		return err
	}
	// The version with Neo4j copied ratings and watchlists every night. Deleting an account no longer
	// reaches the copies, so they go. They go first: that version, which may still run beside this
	// one, deletes from the copies before it deletes from users
	_, err := s.pool.Exec(ctx, `
SELECT pg_advisory_xact_lock(811023740);
DROP TABLE IF EXISTS user_copies, user_copy_records;
`+CatalogSchema)
	return err
}

// chatOwnerFilter returns the SQL condition, with its value as $1, that limits
// chat_messages to one owner. Every read must use it: conv_id comes from the
// client, so on its own it does not prove the caller owns the conversation.
func chatOwnerFilter(owner models.ChatOwner) (cond string, arg string) {
	if owner.UserID != "" {
		return "user_id = $1", owner.UserID
	}
	return "user_id IS NULL AND session_id = $1", owner.SessionID
}

// SaveChatMessage persists a single chat turn. Returns the new row ID. An answer takes a while:
// if the session was merged meanwhile, it belongs to the account, as the rest of the
// conversation does. If the account was deleted, it is not saved, and has ID 0.
func (s *PostgresStore) SaveChatMessage(ctx context.Context, owner models.ChatOwner, convID, role, content string) (int64, error) {
	who, ownerID := `SELECT CASE WHEN merged_at IS NOT NULL THEN user_id END AS account
		FROM anonymous_sessions WHERE uuid = $1 FOR SHARE`, owner.SessionID
	if owner.UserID != "" {
		who, ownerID = `SELECT id AS account FROM users WHERE id = $1 FOR KEY SHARE`, owner.UserID
	}
	var id int64
	err := s.pool.QueryRow(ctx,
		`WITH owner AS (`+who+`)
		 INSERT INTO chat_messages (user_id, session_id, conv_id, role, content)
		 SELECT account, $2::text, $3::text, $4::text, $5::text FROM owner
		 RETURNING id`,
		ownerID, owner.SessionID, convID, role, content,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// ListChatSessions returns the owner's conversations, most recent first.
func (s *PostgresStore) ListChatSessions(ctx context.Context, owner models.ChatOwner, limit int) ([]models.ChatSession, error) {
	cond, arg := chatOwnerFilter(owner)
	rows, err := s.pool.Query(ctx,
		`SELECT conv_id,
		        COALESCE(left((array_agg(content ORDER BY id) FILTER (WHERE role = 'user'))[1], 120), ''),
		        max(created_at),
		        count(*)
		 FROM chat_messages
		 WHERE `+cond+` AND conv_id <> ''
		 GROUP BY conv_id
		 ORDER BY max(created_at) DESC
		 LIMIT $2`,
		arg, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sessions := []models.ChatSession{}
	for rows.Next() {
		var c models.ChatSession
		if err := rows.Scan(&c.ConvID, &c.Title, &c.LastMessageAt, &c.MessageCount); err != nil {
			return nil, err
		}
		sessions = append(sessions, c)
	}
	return sessions, rows.Err()
}

// GetChatHistory returns the last n messages of one of the owner's conversations, oldest first.
func (s *PostgresStore) GetChatHistory(ctx context.Context, owner models.ChatOwner, convID string, n int) ([]models.ChatMessage, error) {
	cond, arg := chatOwnerFilter(owner)
	rows, err := s.pool.Query(ctx,
		`SELECT id, role, content, created_at
		 FROM (
		     SELECT id, role, content, created_at
		     FROM chat_messages
		     WHERE `+cond+` AND conv_id = $2
		     ORDER BY id DESC
		     LIMIT $3
		 ) sub
		 ORDER BY id ASC`,
		arg, convID, n,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	msgs := []models.ChatMessage{}
	for rows.Next() {
		var m models.ChatMessage
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

// ---- User operations ----

// UserRow is a flat row returned from the users table.
type UserRow struct {
	ID           string
	Email        string
	PasswordHash string
	DisplayName  string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// CreateUser inserts a new user row, or returns nil if the email has one already.
func (s *PostgresStore) CreateUser(ctx context.Context, id, email, passwordHash, displayName string) (*UserRow, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO users (id, email, password_hash, display_name)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (email) DO NOTHING
		RETURNING id, email, password_hash, display_name, created_at, updated_at
	`, id, email, passwordHash, displayName)

	u := &UserRow{}
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	return u, nil
}

// GetUserByEmail retrieves a user row by email address, or nil if there is none.
func (s *PostgresStore) GetUserByEmail(ctx context.Context, email string) (*UserRow, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, email, password_hash, display_name, created_at, updated_at
		FROM users WHERE email = $1
	`, email)

	u := &UserRow{}
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get user by email: %w", err)
	}
	return u, nil
}

// GetUserByID retrieves a user row by primary key.
func (s *PostgresStore) GetUserByID(ctx context.Context, id string) (*UserRow, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, email, password_hash, display_name, created_at, updated_at
		FROM users WHERE id = $1
	`, id)

	u := &UserRow{}
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return u, nil
}

// ---- Anonymous session operations ----

// CreateAnonymousSession records a new anonymous session.
func (s *PostgresStore) CreateAnonymousSession(ctx context.Context, uuid, deviceID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO anonymous_sessions (uuid, device_id)
		VALUES ($1, $2)
		ON CONFLICT (uuid) DO NOTHING
	`, uuid, deviceID)
	return err
}

// MergeAnonymousSessions marks anonymous sessions as merged into the given user
// account and moves what belongs to them there: chat messages, devices, ratings, watchlist and
// dismissals. If a title has several ratings, one of the account included, the latest wins. The
// same goes for saves and dismissals.
func (s *PostgresStore) MergeAnonymousSessions(ctx context.Context, sessionUUIDs []string, userID string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Merges into one account take turns, also with its deletion. Actions of the account go on
		account, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID)
		if err != nil {
			return err
		}
		if account.RowsAffected() == 0 {
			return errors.New("the account does not exist")
		}
		for _, stmt := range []string{
			// This waits for actions of the sessions that are being stored. The statements after it
			// see them, and later actions find the session closed
			`UPDATE anonymous_sessions SET merged_at = now(), user_id = $1
			 WHERE uuid = ANY($2) AND merged_at IS NULL`,
			// The tables in the order of migrate, as in DeleteUser
			`UPDATE chat_messages SET user_id = $1
			 WHERE session_id = ANY($2) AND user_id IS NULL`,
			`UPDATE push_devices SET owner_id = $1, owner_type = 'User'
			 WHERE owner_id = ANY($2) AND owner_type = 'Session'`,
			`WITH moved AS (DELETE FROM user_titles WHERE owner_id = ANY($2) RETURNING *)
			 INSERT INTO user_titles (owner_id, kind, media_type, tmdb_id, score, acted_at)
			 SELECT DISTINCT ON (kind, media_type, tmdb_id) $1::text, kind, media_type, tmdb_id, score, acted_at
			 FROM moved ORDER BY kind, media_type, tmdb_id, acted_at DESC
			 ON CONFLICT (owner_id, kind, media_type, tmdb_id) DO UPDATE
			 SET score = excluded.score, acted_at = excluded.acted_at
			 WHERE user_titles.acted_at < excluded.acted_at`,
		} {
			if _, err := tx.Exec(ctx, stmt, userID, sessionUUIDs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("merge sessions: %w", err)
	}
	return nil
}

// ResumeSession returns the latest session of a client that belongs to no account. If
// there is none, it creates one with the given UUID. The app asks twice at the same
// moment when it starts for the first time, and must get the same session both times,
// so requests of one client take turns.
//
// The app identifies itself by the device ID it sends to /auth/anonymous. Older versions
// got a new session with each token renewal, so one device can have several.
func (s *PostgresStore) ResumeSession(ctx context.Context, newUUID, clientID string) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, clientID); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			SELECT uuid FROM anonymous_sessions
			WHERE (uuid = $1 OR device_id = $1) AND merged_at IS NULL AND user_id IS NULL
			ORDER BY created_at DESC LIMIT 1
		`, clientID).Scan(&id)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id = newUUID
		_, err = tx.Exec(ctx, `INSERT INTO anonymous_sessions (uuid, device_id) VALUES ($1, $2)`, newUUID, clientID)
		return err
	})
	return id, err
}

// ClaimSessions assigns a client's unclaimed sessions to an account. They still
// have to be merged.
func (s *PostgresStore) ClaimSessions(ctx context.Context, clientID, userID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE anonymous_sessions SET user_id = $2
		WHERE (uuid = $1 OR device_id = $1) AND merged_at IS NULL AND user_id IS NULL
	`, clientID, userID)
	return err
}

// ClaimedSessions returns the sessions of an account that are not merged yet.
func (s *PostgresStore) ClaimedSessions(ctx context.Context, userID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT uuid FROM anonymous_sessions WHERE user_id = $1 AND merged_at IS NULL
	`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// UserExists tells whether there still is an account with this ID.
func (s *PostgresStore) UserExists(ctx context.Context, id string) (found bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, id).Scan(&found)
	return found, err
}

// DeleteUser deletes an account with everything that belongs to it.
func (s *PostgresStore) DeleteUser(ctx context.Context, userID string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Whoever saves something for this user now waits, and then finds no account
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, userID); err != nil {
			return err
		}
		// From here on no other session can be claimed for the account
		rows, err := tx.Query(ctx, `SELECT uuid FROM anonymous_sessions WHERE user_id = $1`, userID)
		if err != nil {
			return err
		}
		sessions, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		owners := append(sessions, userID)
		for _, stmt := range []string{
			// The tables in the order of migrate, which can run at the same time
			`DELETE FROM refresh_tokens WHERE user_id = ANY($1) OR session_id = ANY($1)`,
			// This waits for actions of the sessions that are being stored, so it comes before user_titles
			`DELETE FROM anonymous_sessions WHERE uuid = ANY($1)`,
			`DELETE FROM chat_messages WHERE user_id = ANY($1) OR session_id = ANY($1)`,
			`DELETE FROM push_devices WHERE owner_id = ANY($1)`,
			`DELETE FROM user_titles WHERE owner_id = ANY($1)`,
			`DELETE FROM users WHERE id = ANY($1)`,
		} {
			if _, err := tx.Exec(ctx, stmt, owners); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	return nil
}

// GetAnonymousSession retrieves an anonymous session by UUID.
func (s *PostgresStore) GetAnonymousSession(ctx context.Context, uuid string) (*AnonymousSessionRow, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT uuid, device_id, created_at, merged_at, user_id
		FROM anonymous_sessions WHERE uuid = $1
	`, uuid)

	a := &AnonymousSessionRow{}
	err := row.Scan(&a.UUID, &a.DeviceID, &a.CreatedAt, &a.MergedAt, &a.UserID)
	if err != nil {
		return nil, fmt.Errorf("get anonymous session: %w", err)
	}
	return a, nil
}

// AnonymousSessionRow is a flat row from anonymous_sessions.
type AnonymousSessionRow struct {
	UUID      string
	DeviceID  string
	CreatedAt time.Time
	MergedAt  *time.Time
	UserID    *string
}

// ---- Refresh token operations ----

// StoreRefreshToken persists a hashed refresh token. replaces is the ID of the
// token it was exchanged for, or empty for a new sign-in.
func (s *PostgresStore) StoreRefreshToken(ctx context.Context, id, userID, sessionID, tokenHash string, anonymous bool, expiresAt time.Time, replaces string) error {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO refresh_tokens (id, user_id, session_id, token_hash, anonymous, expires_at, replaces)
		SELECT $1::text, $2::text, $3::text, $4::text, $5::boolean, $6::timestamptz, NULLIF($7::text, '')
		WHERE $5::boolean OR EXISTS (SELECT 1 FROM users WHERE id = $2 FOR KEY SHARE)
	`, id, userID, sessionID, tokenHash, anonymous, expiresAt, replaces)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("the account does not exist")
	}
	return err
}

// GetRefreshToken returns the active token with this hash, or nil if there is
// none, for example because it was revoked or has expired.
func (s *PostgresStore) GetRefreshToken(ctx context.Context, tokenHash string) (*RefreshTokenRow, error) {
	r := &RefreshTokenRow{}
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, COALESCE(session_id, ''), anonymous, issued_at, expires_at, COALESCE(replaces, '')
		FROM refresh_tokens
		WHERE token_hash = $1
		  AND revoked_at IS NULL
		  AND expires_at > now()
	`, tokenHash).Scan(&r.ID, &r.UserID, &r.SessionID, &r.Anonymous, &r.IssuedAt, &r.ExpiresAt, &r.Replaces)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get refresh token: %w", err)
	}
	return r, nil
}

// RevokeReplacedToken revokes the token that t was exchanged for, and every other
// token it was exchanged for. There are several if the client had to ask again.
func (s *PostgresStore) RevokeReplacedToken(ctx context.Context, t *RefreshTokenRow) error {
	if t.Replaces == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at = now()
		WHERE (id = $1 OR replaces = $1) AND id <> $2 AND revoked_at IS NULL
	`, t.Replaces, t.ID)
	return err
}

// EndSignIn revokes the token with this hash, the one before it, and every token
// that was obtained with either of them, however many renewals ago.
func (s *PostgresStore) EndSignIn(ctx context.Context, tokenHash string) error {
	_, err := s.pool.Exec(ctx, `
		WITH RECURSIVE sign_in AS (
		    SELECT t.id FROM refresh_tokens own
		    JOIN refresh_tokens t ON t.id IN (own.id, own.replaces)
		    WHERE own.token_hash = $1
		  UNION
		    SELECT t.id FROM refresh_tokens t JOIN sign_in ON t.replaces = sign_in.id
		)
		UPDATE refresh_tokens SET revoked_at = now()
		WHERE id IN (SELECT id FROM sign_in) AND revoked_at IS NULL
	`, tokenHash)
	return err
}

// RevokeAllUserRefreshTokens revokes every active token belonging to a user.
func (s *PostgresStore) RevokeAllUserRefreshTokens(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at = now()
		WHERE user_id = $1 AND revoked_at IS NULL
	`, userID)
	return err
}

// RefreshTokenRow is a flat row from refresh_tokens.
type RefreshTokenRow struct {
	ID        string
	UserID    string
	SessionID string
	Anonymous bool
	IssuedAt  time.Time
	ExpiresAt time.Time
	Replaces  string // ID of the token it was exchanged for, empty for a new sign-in
}
