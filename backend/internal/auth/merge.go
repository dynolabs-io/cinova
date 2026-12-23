package auth

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// GraphMerger moves ratings, watchlist and dismissals from anonymous sessions to a user.
type GraphMerger interface {
	MergeSessionsToUser(ctx context.Context, sessionUUIDs []string, userID string) error
}

// sessionStore is the part of the Postgres store that anonymous sessions need.
type sessionStore interface {
	CreateAnonymousSession(ctx context.Context, sessionUUID, deviceID string) error
	FindUnclaimedSessions(ctx context.Context, clientID string) ([]string, error)
	ClaimSessions(ctx context.Context, clientID, userID string) error
	ClaimedSessions(ctx context.Context, userID string) ([]string, error)
	MergeAnonymousSessions(ctx context.Context, sessionUUIDs []string, userID string) error
}

// anonymousSessionFor returns the device's latest session that belongs to no account, or creates one.
// Device IDs that are not UUIDs are shared placeholders, so they always get a new session.
func anonymousSessionFor(ctx context.Context, pg sessionStore, deviceID string) (string, error) {
	if _, err := uuid.Parse(deviceID); err == nil {
		sessions, err := pg.FindUnclaimedSessions(ctx, deviceID)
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
// The sessions are claimed for the account first. The app forgets its device ID when
// the user signs out, so after a failed merge nothing else would lead back to them.
func mergeAnonymousSessions(ctx context.Context, pg sessionStore, graph GraphMerger, clientID, userID string) error {
	if _, err := uuid.Parse(clientID); err != nil {
		return fmt.Errorf("client session id is not a UUID: %w", err)
	}
	if err := pg.ClaimSessions(ctx, clientID, userID); err != nil {
		return fmt.Errorf("claim sessions: %w", err)
	}
	return mergeClaimedSessions(ctx, pg, graph, userID)
}

// mergeClaimedSessions merges the sessions that are claimed for an account and not
// merged yet. All of them are merged together: older app versions started a new one
// with every token renewal, so a device can have hundreds, and the app is waiting.
//
// The graph is merged first. That step is idempotent, and Postgres marks the
// sessions as merged, so after a failure this can simply run again.
func mergeClaimedSessions(ctx context.Context, pg sessionStore, graph GraphMerger, userID string) error {
	sessions, err := pg.ClaimedSessions(ctx, userID)
	if err != nil {
		return fmt.Errorf("find claimed sessions: %w", err)
	}
	if len(sessions) == 0 {
		return nil
	}
	if err := graph.MergeSessionsToUser(ctx, sessions, userID); err != nil {
		return fmt.Errorf("merge graph sessions: %w", err)
	}
	if err := pg.MergeAnonymousSessions(ctx, sessions, userID); err != nil {
		return fmt.Errorf("merge postgres sessions: %w", err)
	}
	return nil
}
