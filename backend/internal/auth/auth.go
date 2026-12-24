package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/bcrypt"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// ctxKey is an unexported type for context keys in this package.
type ctxKey int

const (
	ctxKeyUserID    ctxKey = iota
	ctxKeySessionID ctxKey = iota
	ctxKeyAnonymous ctxKey = iota
)

// WithOwner returns a context in which the functions below find who sent the request.
func WithOwner(ctx context.Context, userID, sessionID string, anonymous bool) context.Context {
	ctx = context.WithValue(ctx, ctxKeyUserID, userID)
	ctx = context.WithValue(ctx, ctxKeySessionID, sessionID)
	return context.WithValue(ctx, ctxKeyAnonymous, anonymous)
}

// UserIDFromCtx returns the authenticated user ID from the request context.
func UserIDFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(ctxKeyUserID).(string)
	return v
}

// SessionIDFromCtx returns the session UUID from the request context.
func SessionIDFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(ctxKeySessionID).(string)
	return v
}

// IsAnonymousFromCtx returns true if the request is from an anonymous session.
func IsAnonymousFromCtx(ctx context.Context) bool {
	v, _ := ctx.Value(ctxKeyAnonymous).(bool)
	return v
}

// Handler holds dependencies for auth HTTP handlers.
type Handler struct {
	pg       *store.PostgresStore
	redis    *store.RedisStore
	jwtSvc   *JWTService
	turns    chan struct{} // as many as passwords may be worked on at the same time
	patience time.Duration // how long a password waits for its turn
}

// NewHandler creates a new auth Handler.
func NewHandler(pg *store.PostgresStore, redis *store.RedisStore, jwtSvc *JWTService) *Handler {
	return &Handler{pg: pg, redis: redis, jwtSvc: jwtSvc, turns: make(chan struct{}, 2), patience: 5 * time.Second}
}

// takeTurn waits until this request may work on a password. One keeps a processor busy for about
// 50 ms: many at the same time would hold up everything else, also the count of the tries to sign in.
// done gives the turn back and can be called more than once.
func (h *Handler) takeTurn(ctx context.Context) (done func(), ok bool) {
	ctx, cancel := context.WithTimeout(ctx, h.patience)
	defer cancel()
	select {
	case h.turns <- struct{}{}:
		return sync.OnceFunc(func() { <-h.turns }), true
	case <-ctx.Done():
		return nil, false
	}
}

// maxText is the length in bytes of an email address, a name or a device ID. None needs more, and an
// index of PostgreSQL takes no text of a few thousand.
const maxText = 320

// storable tells whether PostgreSQL takes s: it refuses a text with a zero byte.
func storable(s string) bool {
	return len(s) <= maxText && !strings.ContainsRune(s, 0)
}

// AnonymousHandler handles POST /api/v1/auth/anonymous.
// Returns a JWT for the device's current anonymous session, or for a new one.
// The app calls this each time its access token expires, so the session has to
// stay the same or the watchlist and ratings would be lost with every renewal.
func (h *Handler) AnonymousHandler(w http.ResponseWriter, r *http.Request) {
	var req models.AnonymousRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err.Error() != "EOF" {
		writeError(w, "invalid_request", "cannot decode request body", http.StatusBadRequest)
		return
	}

	if !storable(req.DeviceID) {
		writeError(w, "invalid_request", "device_id is not valid", http.StatusBadRequest)
		return
	}

	sessionUUID, err := anonymousSessionFor(r.Context(), h.pg, req.DeviceID)
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("anonymous session")
		writeError(w, "internal_error", "failed to create session", http.StatusInternalServerError)
		return
	}

	accessToken, refreshToken, err := h.issueTokenPair(r.Context(), sessionUUID, sessionUUID, true, "")
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("issue anonymous token pair")
		writeError(w, "internal_error", "failed to issue tokens", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusCreated, models.TokenResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    h.jwtSvc.AccessTTLSec(),
		UserID:       sessionUUID,
		Anonymous:    true,
	})
}

// SignupHandler handles POST /api/v1/auth/signup.
func (h *Handler) SignupHandler(w http.ResponseWriter, r *http.Request) {
	var req models.SignupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, "invalid_request", "cannot decode request body", http.StatusBadRequest)
		return
	}

	if req.Email == "" || req.Password == "" || !storable(req.Email) {
		writeError(w, "invalid_request", "a valid email and a password are required", http.StatusBadRequest)
		return
	}

	if !storable(req.DisplayName) {
		writeError(w, "invalid_request", "display_name is not valid", http.StatusBadRequest)
		return
	}

	if utf8.RuneCountInString(req.Password) < 8 || len(req.Password) > 72 { // bcrypt takes no more
		writeError(w, "invalid_request", "password must have at least 8 characters and at most 72 bytes", http.StatusBadRequest)
		return
	}

	// Check for existing account
	existing, err := h.pg.GetUserByEmail(r.Context(), req.Email)
	if err == nil && existing != nil {
		writeError(w, "conflict", "email already registered", http.StatusConflict)
		return
	}

	done, ok := h.takeTurn(r.Context())
	if !ok {
		writeError(w, "busy", "too many people are signing in, please try again", http.StatusServiceUnavailable)
		return
	}
	defer done()
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	done()
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("bcrypt hash")
		writeError(w, "internal_error", "failed to hash password", http.StatusInternalServerError)
		return
	}

	userID := uuid.New().String()
	user, err := h.pg.CreateUser(r.Context(), userID, req.Email, string(hash), req.DisplayName)
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("create user")
		writeError(w, "internal_error", "failed to create user", http.StatusInternalServerError)
		return
	}
	if user == nil { // signed up twice at the same time
		writeError(w, "conflict", "email already registered", http.StatusConflict)
		return
	}

	h.mergeOnSignIn(r.Context(), req.SessionUUID, user.ID)

	accessToken, refreshToken, err := h.issueTokenPair(r.Context(), user.ID, "", false, "")
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("issue token pair on signup")
		writeError(w, "internal_error", "failed to issue tokens", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusCreated, models.TokenResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    h.jwtSvc.AccessTTLSec(),
		UserID:       user.ID,
		Anonymous:    false,
	})
}

// LoginHandler handles POST /api/v1/auth/login.
func (h *Handler) LoginHandler(w http.ResponseWriter, r *http.Request) {
	var req models.LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, "invalid_request", "cannot decode request body", http.StatusBadRequest)
		return
	}

	if req.Email == "" || req.Password == "" || !storable(req.Email) {
		writeError(w, "invalid_request", "a valid email and a password are required", http.StatusBadRequest)
		return
	}

	user, err := h.pg.GetUserByEmail(r.Context(), req.Email)
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("look up the account to sign in")
		writeError(w, "internal_error", "failed to sign in", http.StatusInternalServerError)
		return
	}

	// The turn comes before the count: who does not get one has not tried a password.
	done, ok := h.takeTurn(r.Context())
	if !ok {
		writeError(w, "busy", "too many people are signing in, please try again", http.StatusServiceUnavailable)
		return
	}
	defer done()

	// Also for an email without an account: the answer must not tell which ones exist.
	allowed, err := h.redis.CountSignIn(r.Context(), req.Email)
	if err != nil {
		log.Warn().Err(err).Ctx(r.Context()).Msg("count the tries to sign in failed, allowing this one")
	} else if !allowed {
		writeError(w, "rate_limited", "too many tries to sign in, please wait", http.StatusTooManyRequests)
		return
	}
	if user == nil {
		writeError(w, "unauthorized", "invalid credentials", http.StatusUnauthorized)
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		writeError(w, "unauthorized", "invalid credentials", http.StatusUnauthorized)
		return
	}
	done()
	if err := h.redis.ForgetSignIns(r.Context(), req.Email); err != nil {
		log.Warn().Err(err).Ctx(r.Context()).Msg("forget the tries to sign in")
	}

	h.mergeOnSignIn(r.Context(), req.SessionUUID, user.ID)

	accessToken, refreshToken, err := h.issueTokenPair(r.Context(), user.ID, "", false, "")
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("issue token pair on login")
		writeError(w, "internal_error", "failed to issue tokens", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, models.TokenResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    h.jwtSvc.AccessTTLSec(),
		UserID:       user.ID,
		Anonymous:    false,
	})
}

// mergeOnSignIn moves what the device did anonymously to the account that signs in.
// A failure does not stop the sign-in: RefreshHandler tries again later.
func (h *Handler) mergeOnSignIn(ctx context.Context, clientID, userID string) {
	if uuid.Validate(clientID) != nil { // none, or the placeholder of a client without a device ID
		return
	}
	// The app gives up on a sign-in after 15 seconds, and it can have waited for its turn before
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := mergeAnonymousSessions(ctx, h.pg, clientID, userID); err != nil {
		log.Error().Err(err).Ctx(ctx).Msg("merge anonymous sessions, will be retried")
		return
	}
	if err := h.redis.InvalidateRecommendations(ctx, userID); err != nil {
		log.Warn().Err(err).Ctx(ctx).Msg("recommendations from before the merge stay until they expire")
	}
}

// finishMerge merges sessions that are left over from a failed merge, if there are any.
func (h *Handler) finishMerge(ctx context.Context, userID string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := mergeClaimedSessions(ctx, h.pg, userID); err != nil {
		log.Error().Err(err).Ctx(ctx).Msg("finish merge of anonymous sessions")
	}
}

// RefreshHandler handles POST /api/v1/auth/refresh.
//
// A refresh token stays valid until its replacement is used. The answer to this
// request can get lost on a phone, and the client must then be able to ask again.
func (h *Handler) RefreshHandler(w http.ResponseWriter, r *http.Request) {
	var req models.RefreshRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, "invalid_request", "cannot decode request body", http.StatusBadRequest)
		return
	}

	if req.RefreshToken == "" {
		writeError(w, "invalid_request", "refresh_token is required", http.StatusBadRequest)
		return
	}

	// Validate JWT signature and kind
	claims, err := h.jwtSvc.ValidateToken(req.RefreshToken)
	if err != nil {
		writeError(w, "unauthorized", "invalid refresh token", http.StatusUnauthorized)
		return
	}

	if claims.Kind != TokenKindRefresh {
		writeError(w, "unauthorized", "not a refresh token", http.StatusUnauthorized)
		return
	}

	// Verify token is in the database and not revoked
	tokenHash := hashToken(req.RefreshToken)
	row, err := h.pg.GetRefreshToken(r.Context(), tokenHash)
	if err != nil {
		// Not a 401: that would make the app sign the user out
		log.Error().Err(err).Ctx(r.Context()).Msg("look up refresh token")
		writeError(w, "internal_error", "failed to look up token", http.StatusInternalServerError)
		return
	}
	if row == nil {
		writeError(w, "unauthorized", "refresh token not found or expired", http.StatusUnauthorized)
		return
	}

	// The client has this token, so it no longer needs the one before it
	if err := h.pg.RevokeReplacedToken(r.Context(), row); err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("revoke replaced refresh token")
		writeError(w, "internal_error", "failed to rotate token", http.StatusInternalServerError)
		return
	}

	if !row.Anonymous {
		// Not part of the answer: the app must not wait for a merge to renew a token
		go h.finishMerge(context.WithoutCancel(r.Context()), row.UserID)
	}

	accessToken, newRefreshToken, err := h.issueTokenPair(r.Context(), row.UserID, row.SessionID, row.Anonymous, row.ID)
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("issue token pair on refresh")
		writeError(w, "internal_error", "failed to issue tokens", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, models.TokenResponse{
		AccessToken:  accessToken,
		RefreshToken: newRefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    h.jwtSvc.AccessTTLSec(),
		UserID:       row.UserID,
		Anonymous:    row.Anonymous,
	})
}

// LogoutHandler handles POST /api/v1/auth/logout. It ends the sign-in that the
// refresh token belongs to. Access tokens stay valid until they expire.
func (h *Handler) LogoutHandler(w http.ResponseWriter, r *http.Request) {
	var req models.RefreshRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RefreshToken == "" {
		writeError(w, "invalid_request", "refresh_token is required", http.StatusBadRequest)
		return
	}
	if err := h.pg.EndSignIn(r.Context(), hashToken(req.RefreshToken)); err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("end sign-in")
		writeError(w, "internal_error", "failed to sign out", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// DeleteAccountHandler handles DELETE /api/v1/me. It deletes the account of the signed-in user
// and all its data.
func (h *Handler) DeleteAccountHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if IsAnonymousFromCtx(ctx) {
		writeError(w, "forbidden", "not signed in", http.StatusForbidden)
		return
	}
	// It goes on when the app is closed
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := h.deleteAccount(ctx, UserIDFromCtx(ctx)); err != nil {
		// With the context of the deletion: it goes on when the person has left, and counts as failed.
		log.Error().Err(err).Ctx(ctx).Msg("delete account")
		writeError(w, "internal_error", "failed to delete the account", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) deleteAccount(ctx context.Context, userID string) error {
	if err := h.pg.DeleteUser(ctx, userID); err != nil {
		return err
	}
	if err := h.redis.InvalidateRecommendations(ctx, userID); err != nil {
		log.Warn().Err(err).Ctx(ctx).Msg("cached recommendations of a deleted account stay until they expire")
	}
	return nil
}

// ExtractSession is middleware that parses the Bearer JWT and injects
// userID, sessionID, and anonymous flag into the request context.
// Requests without a valid token are rejected with 401.
func (h *Handler) ExtractSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" {
			writeError(w, "unauthorized", "Authorization header required", http.StatusUnauthorized)
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			writeError(w, "unauthorized", "Authorization header must be Bearer <token>", http.StatusUnauthorized)
			return
		}

		claims, err := h.jwtSvc.ValidateToken(parts[1])
		if err != nil {
			writeError(w, "unauthorized", "invalid or expired token", http.StatusUnauthorized)
			return
		}

		if claims.Kind != TokenKindAccess {
			writeError(w, "unauthorized", "not an access token", http.StatusUnauthorized)
			return
		}

		// Another phone can still have a token of a deleted account. Without an answer from the
		// database the token counts: it is valid for minutes only.
		if !claims.Anonymous {
			lookup, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			found, err := h.pg.UserExists(lookup, claims.UserID)
			cancel()
			if err != nil {
				log.Error().Err(err).Ctx(r.Context()).Msg("look up the account of a token")
			} else if !found {
				writeError(w, "unauthorized", "the account does not exist", http.StatusUnauthorized)
				return
			}
		}

		next.ServeHTTP(w, r.WithContext(WithOwner(r.Context(), claims.UserID, claims.SessionID, claims.Anonymous)))
	})
}

// issueTokenPair generates an access + refresh token pair and stores the
// refresh token in Postgres. replaces is the ID of the refresh token that was
// used to ask for this pair, or empty for a new sign-in.
func (h *Handler) issueTokenPair(ctx context.Context, userID, sessionID string, anonymous bool, replaces string) (accessToken, refreshToken string, err error) {
	accessToken, err = h.jwtSvc.GenerateAccessToken(userID, sessionID, anonymous)
	if err != nil {
		return "", "", err
	}

	refreshToken, err = h.jwtSvc.GenerateRefreshToken(userID, sessionID, anonymous)
	if err != nil {
		return "", "", err
	}

	tokenID := uuid.New().String()
	tokenHash := hashToken(refreshToken)
	expiresAt := time.Now().Add(time.Duration(h.jwtSvc.refreshTTLSec) * time.Second)

	if err := h.pg.StoreRefreshToken(ctx, tokenID, userID, sessionID, tokenHash, anonymous, expiresAt, replaces); err != nil {
		return "", "", err
	}

	return accessToken, refreshToken, nil
}

// hashToken returns the SHA-256 hex digest of a token string.
// Tokens are never stored in plain text.
func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// writeJSON encodes v as JSON and writes it to w with the given status code.
func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Error().Err(err).Msg("write json response")
	}
}

// writeError writes a standard JSON error response.
func writeError(w http.ResponseWriter, errCode, message string, status int) {
	writeJSON(w, status, models.ErrorResponse{
		Error:   errCode,
		Message: message,
		Code:    status,
	})
}
