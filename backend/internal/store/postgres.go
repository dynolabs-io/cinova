package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dynolabs-io/cinova/backend/internal/models"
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
		return nil, fmt.Errorf("pgx parse config: %w", err)
	}
	cfg.MaxConns = 20
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute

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

// migrate applies idempotent DDL for the Cinova schema.
func (s *PostgresStore) migrate(ctx context.Context) error {
	ddl := `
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

CREATE INDEX IF NOT EXISTS idx_refresh_tokens_token_hash ON refresh_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_refresh_tokens_user_id    ON refresh_tokens(user_id);
CREATE INDEX IF NOT EXISTS idx_anon_sessions_user_id     ON anonymous_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_anon_sessions_device_id   ON anonymous_sessions(device_id);

CREATE TABLE IF NOT EXISTS push_tokens (
    user_id    TEXT        NOT NULL PRIMARY KEY,
    token      TEXT        NOT NULL,
    platform   TEXT        NOT NULL DEFAULT 'unknown',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_push_tokens_token ON push_tokens (token);

CREATE TABLE IF NOT EXISTS chat_messages (
    id         BIGSERIAL    PRIMARY KEY,
    user_id    TEXT,
    session_id TEXT         NOT NULL,
    role       TEXT         NOT NULL CHECK (role IN ('user', 'assistant')),
    content    TEXT         NOT NULL,
    created_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_chat_messages_session ON chat_messages (session_id, created_at);
CREATE INDEX IF NOT EXISTS idx_chat_messages_user    ON chat_messages (user_id,    created_at);

-- Conversations: rows written before conv_id existed form one conversation per owner.
-- Signed-in users have an empty session_id, so those rows fall back to the user ID.
ALTER TABLE chat_messages ADD COLUMN IF NOT EXISTS conv_id TEXT;
UPDATE chat_messages SET conv_id = COALESCE(NULLIF(session_id, ''), user_id, '') WHERE conv_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_chat_messages_conv ON chat_messages (conv_id, created_at);
`
	_, err := s.pool.Exec(ctx, ddl)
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

// SaveChatMessage persists a single chat turn. Returns the new row ID.
func (s *PostgresStore) SaveChatMessage(ctx context.Context, owner models.ChatOwner, convID, role, content string) (int64, error) {
	var uid *string
	if owner.UserID != "" {
		uid = &owner.UserID
	}
	var id int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO chat_messages (user_id, session_id, conv_id, role, content)
		 VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		uid, owner.SessionID, convID, role, content,
	).Scan(&id)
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

// CreateUser inserts a new user and returns the created row.
func (s *PostgresStore) CreateUser(ctx context.Context, id, email, passwordHash, displayName string) (*UserRow, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO users (id, email, password_hash, display_name)
		VALUES ($1, $2, $3, $4)
		RETURNING id, email, password_hash, display_name, created_at, updated_at
	`, id, email, passwordHash, displayName)

	u := &UserRow{}
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.CreatedAt, &u.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	return u, nil
}

// GetUserByEmail retrieves a user row by email address.
func (s *PostgresStore) GetUserByEmail(ctx context.Context, email string) (*UserRow, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, email, password_hash, display_name, created_at, updated_at
		FROM users WHERE email = $1
	`, email)

	u := &UserRow{}
	err := row.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.CreatedAt, &u.UpdatedAt)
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

// MergeAnonymousSession marks an anonymous session as merged into the given
// user account and moves its chat messages there. The caller is responsible for
// also merging Neo4j graph edges (see graph.MergeSessionToUser).
func (s *PostgresStore) MergeAnonymousSession(ctx context.Context, sessionUUID, userID string) error {
	_, err := s.pool.Exec(ctx, `
		WITH merged AS (
		    UPDATE anonymous_sessions
		    SET merged_at = now(), user_id = $1
		    WHERE uuid = $2 AND merged_at IS NULL
		)
		UPDATE chat_messages
		SET user_id = $1
		WHERE session_id = $2 AND user_id IS NULL
	`, userID, sessionUUID)
	return err
}

// FindUnmergedSessions returns the UUIDs of anonymous sessions that belong to a
// client and are not merged into an account yet. The app identifies itself by
// the device ID it sent to /auth/anonymous, and gets a new session UUID each
// time its token is renewed, so one device can have several.
func (s *PostgresStore) FindUnmergedSessions(ctx context.Context, clientID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT uuid FROM anonymous_sessions
		WHERE (uuid = $1 OR device_id = $1) AND merged_at IS NULL
		ORDER BY created_at
	`, clientID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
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

// StoreRefreshToken persists a hashed refresh token.
func (s *PostgresStore) StoreRefreshToken(ctx context.Context, id, userID, sessionID, tokenHash string, anonymous bool, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO refresh_tokens (id, user_id, session_id, token_hash, anonymous, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, id, userID, sessionID, tokenHash, anonymous, expiresAt)
	return err
}

// GetRefreshToken retrieves an active (non-revoked, non-expired) refresh token row by hash.
func (s *PostgresStore) GetRefreshToken(ctx context.Context, tokenHash string) (*RefreshTokenRow, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, user_id, session_id, anonymous, issued_at, expires_at
		FROM refresh_tokens
		WHERE token_hash = $1
		  AND revoked_at IS NULL
		  AND expires_at > now()
	`, tokenHash)

	r := &RefreshTokenRow{}
	err := row.Scan(&r.ID, &r.UserID, &r.SessionID, &r.Anonymous, &r.IssuedAt, &r.ExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("get refresh token: %w", err)
	}
	return r, nil
}

// RevokeRefreshToken marks a refresh token as revoked by its DB ID.
func (s *PostgresStore) RevokeRefreshToken(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE refresh_tokens SET revoked_at = now() WHERE id = $1
	`, id)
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
}
