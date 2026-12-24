package auth

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/bcrypt"

	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// Without an answer from the database nobody may read that the password is wrong. Needs disposable
// databases in TEST_DATABASE_URL and TEST_REDIS_URL.
func TestAnOutageIsNoWrongPassword(t *testing.T) {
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
	h := NewHandler(pg, redis, NewJWTService("test-secret-of-32-characters-long", 900, 3600))
	hash, err := bcrypt.GenerateFromPassword([]byte("right password"), bcrypt.MinCost)
	must(err)
	user := uuid.NewString()
	_, err = pg.CreateUser(ctx, user, user+"@example.com", string(hash), "Test")
	must(err)

	var written bytes.Buffer
	before := log.Logger
	log.Logger = zerolog.New(&written)
	t.Cleanup(func() { log.Logger = before })
	signIn := func(email, password string, want int, logged bool) {
		t.Helper()
		written.Reset()
		w := httptest.NewRecorder()
		h.LoginHandler(w, httptest.NewRequest(http.MethodPost, "/",
			strings.NewReader(`{"email":"`+email+`","password":"`+password+`"}`)))
		if w.Code != want || (written.Len() > 0) != logged {
			t.Errorf("%q: status %d, want %d; the log says %q", email, w.Code, want, written.String())
		}
	}
	signIn(user+"@example.com", "right password", http.StatusOK, false)
	signIn(user+"@example.com", "wrong password", http.StatusUnauthorized, false)
	signIn("nobody-"+user+"@example.com", "right password", http.StatusUnauthorized, false)
	signIn(`zero\u0000`+user+"@example.com", "right password", http.StatusBadRequest, false)
	pg.Close()
	signIn(user+"@example.com", "right password", http.StatusInternalServerError, true)

	// The deletion of an account goes on when the person has left. That it failed is our failure, so
	// the line must not have the ended context of the request, see telemetry.canceled.
	var ended error
	log.Logger = log.Logger.Hook(zerolog.HookFunc(func(e *zerolog.Event, _ zerolog.Level, _ string) {
		ended = e.GetCtx().Err()
	}))
	written.Reset()
	left, leave := context.WithCancel(WithOwner(ctx, user, "", false))
	leave()
	w := httptest.NewRecorder()
	h.DeleteAccountHandler(w, httptest.NewRequest(http.MethodDelete, "/", nil).WithContext(left))
	if w.Code != http.StatusInternalServerError || !strings.Contains(written.String(), "delete account") || ended != nil {
		t.Errorf("status %d, the context of the line: %v, the log says %q", w.Code, ended, written.String())
	}
}
