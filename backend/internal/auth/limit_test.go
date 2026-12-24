package auth

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// Nobody can try passwords without an end. Needs disposable databases in TEST_DATABASE_URL and
// TEST_REDIS_URL.
func TestTriesToSignInAreLimited(t *testing.T) {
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
	redisURL, silence := silenceable(t, redisURL)
	redis, err := store.NewRedisStore(ctx, redisURL)
	must(err)
	h := NewHandler(pg, redis, NewJWTService("test-secret-of-32-characters-long", 900, 3600))
	hash, err := bcrypt.GenerateFromPassword([]byte("right password"), bcrypt.MinCost)
	must(err)
	account := func() string {
		id := uuid.NewString()
		_, err := pg.CreateUser(ctx, id, id+"@example.com", string(hash), "Test")
		must(err)
		return id + "@example.com"
	}
	status := func(email, password string) int {
		w := httptest.NewRecorder()
		h.LoginHandler(w, httptest.NewRequest(http.MethodPost, "/",
			strings.NewReader(`{"email":"`+email+`","password":"`+password+`"}`)))
		return w.Code
	}
	signIn := func(email, password string, times, want int) {
		t.Helper()
		for i := range times {
			if got := status(email, password); got != want {
				t.Fatalf("%q, try %d: status %d, want %d", password, i+1, got, want)
			}
		}
	}

	// The right password starts the count again
	attacked, other := account(), account()
	signIn(attacked, "wrong password", 9, http.StatusUnauthorized)
	signIn(attacked, "right password", 1, http.StatusOK)
	signIn(attacked, "wrong password", 10, http.StatusUnauthorized)
	// After ten wrong ones even the right one has to wait, or the answer would tell it
	signIn(attacked, "wrong password", 1, http.StatusTooManyRequests)
	signIn(attacked, "right password", 1, http.StatusTooManyRequests)
	signIn(other, "right password", 1, http.StatusOK)

	// An email without an account gets the same answers
	nobody := "nobody-" + uuid.NewString() + "@example.com"
	signIn(nobody, "wrong password", 10, http.StatusUnauthorized)
	signIn(nobody, "wrong password", 1, http.StatusTooManyRequests)

	// Tries at the same time do not slip through
	var together sync.WaitGroup
	var mu sync.Mutex
	answers := map[int]int{}
	burst := account()
	for range 40 {
		together.Add(1)
		go func() {
			defer together.Done()
			code := status(burst, "wrong password")
			mu.Lock()
			defer mu.Unlock()
			answers[code]++
		}()
	}
	together.Wait()
	if answers[http.StatusUnauthorized] != 10 || answers[http.StatusTooManyRequests] != 30 {
		t.Errorf("40 tries at once: %v", answers)
	}

	// Who gets no turn has not tried a password. The turns come back, also after a wrong one
	patient, waiting := h.patience, account()
	h.patience = time.Millisecond
	for range cap(h.turns) {
		h.turns <- struct{}{}
	}
	signIn(waiting, "right password", 11, http.StatusServiceUnavailable)
	w := httptest.NewRecorder()
	h.SignupHandler(w, httptest.NewRequest(http.MethodPost, "/",
		strings.NewReader(`{"email":"new-`+uuid.NewString()+`@example.com","password":"right password"}`)))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("a sign-up without a turn: status %d", w.Code)
	}
	for range cap(h.turns) {
		<-h.turns
	}
	h.patience = patient
	signIn(waiting, "right password", 1, http.StatusOK)
	if taken := len(h.turns); taken != 0 {
		t.Errorf("%d turns were not given back", taken)
	}

	if cap(h.turns) > 2 {
		t.Errorf("%d passwords at the same time: measured was that two leave room for the count", cap(h.turns))
	}

	// Two sign-ups with one email at the same time make one account
	twice := `{"email":"twice-` + uuid.NewString() + `@example.com","password":"right password"}`
	codes := make(chan int, 2)
	for range 2 {
		go func() {
			w := httptest.NewRecorder()
			h.SignupHandler(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(twice)))
			codes <- w.Code
		}()
	}
	if one, two := <-codes, <-codes; one+two != http.StatusCreated+http.StatusConflict {
		t.Errorf("signed up twice at the same time: %d and %d", one, two)
	}

	// Without the cache people can still sign in, also if it takes the question and never answers.
	// The app gives up after 15 seconds.
	silence()
	start := time.Now()
	w = httptest.NewRecorder()
	h.LoginHandler(w, httptest.NewRequest(http.MethodPost, "/",
		strings.NewReader(`{"email":"`+other+`","password":"right password","session_uuid":"`+uuid.NewString()+`"}`)))
	if took := time.Since(start); w.Code != http.StatusOK || took > 5*time.Second {
		t.Errorf("with a silent cache: status %d after %s", w.Code, took)
	}
	must(redis.Close())
	signIn(attacked, "right password", 1, http.StatusOK)
}

func TestPasswordsThatAreTooShortOrTooLong(t *testing.T) {
	for _, password := range []string{"1234567", "üüüüüüü", strings.Repeat("x", 73), strings.Repeat("ü", 37)} {
		w := httptest.NewRecorder()
		NewHandler(nil, nil, nil).SignupHandler(w, httptest.NewRequest(http.MethodPost, "/",
			strings.NewReader(`{"email":"a@example.com","password":"`+password+`"}`)))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%q: status %d", password, w.Code)
		}
	}
}

// silenceable stands between a test and a cache. After silence it still takes requests, but the
// answers no longer come.
func silenceable(t *testing.T, cache string) (address string, silence func()) {
	t.Helper()
	u, err := url.Parse(cache)
	if err != nil {
		t.Fatal(err)
	}
	real := u.Host
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var silent atomic.Bool
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", real)
			if err != nil {
				client.Close()
				continue
			}
			go func() {
				_, _ = io.Copy(server, client)
				server.Close()
			}()
			go func() {
				buf := make([]byte, 4096)
				for {
					n, err := server.Read(buf)
					if err != nil {
						client.Close()
						return
					}
					if !silent.Load() {
						_, _ = client.Write(buf[:n])
					}
				}
			}()
		}
	}()
	u.Host = l.Addr().String()
	return u.String(), func() { silent.Store(true) }
}
