package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// TestDeleteAccount needs disposable databases in TEST_DATABASE_URL and TEST_REDIS_URL.
func TestDeleteAccount(t *testing.T) {
	dsn, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dsn == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL or TEST_REDIS_URL is not set")
	}
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pg, err := store.NewPostgresStore(ctx, dsn)
	must(err)
	defer pg.Close()
	redis, err := store.NewRedisStore(ctx, redisURL)
	must(err)
	graph := &fakeGraph{}
	h := NewHandler(pg, redis, NewJWTService("test-secret-of-32-characters-long", 900, 3600), graph)

	user, session, device := uuid.NewString(), uuid.NewString(), uuid.NewString()
	_, err = pg.CreateUser(ctx, user, user+"@example.com", "hash", "Test")
	must(err)
	must(pg.CreateAnonymousSession(ctx, session, device))
	must(pg.ClaimSessions(ctx, device, user))
	must(pg.MergeAnonymousSessions(ctx, []string{session}, user))
	must(redis.Set(ctx, "cinova:rec:"+user+":US", "[]", 0))
	access, refresh, err := h.issueTokenPair(ctx, user, "", false, "")
	must(err)
	anonymous, _, err := h.issueTokenPair(ctx, uuid.NewString(), uuid.NewString(), true, "")
	must(err)

	deleteWith := func(token string) int {
		req, w := httptest.NewRequest(http.MethodDelete, "/api/v1/me", nil), httptest.NewRecorder()
		req.Header.Set("Authorization", "Bearer "+token)
		h.ExtractSession(http.HandlerFunc(h.DeleteAccountHandler)).ServeHTTP(w, req)
		return w.Code
	}
	if code := deleteWith(anonymous); code != http.StatusForbidden || graph.deleted != nil {
		t.Errorf("without an account: status %d, deleted %v", code, graph.deleted)
	}
	graph.err = errors.New("graph down")
	if code := deleteWith(access); code != http.StatusInternalServerError {
		t.Errorf("graph down: status %d", code)
	}
	graph.err = nil
	if code := deleteWith(access); code != http.StatusOK {
		t.Errorf("status %d", code)
	}
	if want := []string{user, session}; !reflect.DeepEqual(graph.deleted, want) {
		t.Errorf("deleted %v in the graph, want %v", graph.deleted, want)
	}
	if found, err := pg.UserExists(ctx, user); err != nil || found {
		t.Errorf("the account is still there: %v, %v", found, err)
	}
	if cached, _ := redis.GetCachedRecommendations(ctx, user, "US"); cached != nil {
		t.Errorf("still cached: %s", cached)
	}

	// A second phone
	if code := deleteWith(access); code != http.StatusUnauthorized {
		t.Errorf("old access token: status %d", code)
	}
	w := httptest.NewRecorder()
	h.RefreshHandler(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"refresh_token":"`+refresh+`"}`)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("old refresh token: status %d", w.Code)
	}
}
