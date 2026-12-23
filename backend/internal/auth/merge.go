package auth

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// GraphMerger moves ratings, watchlist and dismissals from an anonymous session to a user.
type GraphMerger interface {
	MergeSessionToUser(ctx context.Context, sessionUUID, userID string) error
}

// sessionStore is the part of the Postgres store that anonymous sessions need.
type sessionStore interface {
	CreateAnonymousSession(ctx context.Context, sessionUUID, deviceID string) error
	FindUnmergedSessions(ctx context.Context, clientID string) ([]string, error)
	MergeAnonymousSession(ctx context.Context, sessionUUID, userID string) error
}

// anonymousSessionFor returns the device's latest unmerged session, or creates one.
// Device IDs that are not UUIDs are shared placeholders, so they always get a new session.
func anonymousSessionFor(ctx context.Context, pg sessionStore, deviceID string) (string, error) {
	if _, err := uuid.Parse(deviceID); err == nil {
		sessions, err := pg.FindUnmergedSessions(ctx, deviceID)
		if err != nil {
			return "", fmt.Errorf("find sessions: %w", err)
		}
		if len(sessions) > 0 {
			return sessions[len(sessions)-1], nil
		}
	}
	sessionUUID := uuid.New().String()
	if err := pg.CreateAnonymousSession(ctx, sessionUUID, deviceID); err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	return sessionUUID, nil
}

// mergeAnonymousSessions moves everything a client did before signing in to the
// user account. clientID must be a UUID: clients without a device ID all send
// the same placeholder, and accepting it would merge other people's sessions.
//
// The graph is merged first. That step is idempotent, and Postgres marks the
// session as merged, so a failure leaves the session to be merged at next login.
func mergeAnonymousSessions(ctx context.Context, pg sessionStore, graph GraphMerger, clientID, userID string) error {
	if _, err := uuid.Parse(clientID); err != nil {
		return fmt.Errorf("client session id is not a UUID: %w", err)
	}
	sessions, err := pg.FindUnmergedSessions(ctx, clientID)
	if err != nil {
		return fmt.Errorf("find sessions: %w", err)
	}
	for _, s := range sessions {
		if err := graph.MergeSessionToUser(ctx, s, userID); err != nil {
			return fmt.Errorf("merge graph session: %w", err)
		}
		if err := pg.MergeAnonymousSession(ctx, s, userID); err != nil {
			return fmt.Errorf("merge postgres session: %w", err)
		}
	}
	return nil
}
