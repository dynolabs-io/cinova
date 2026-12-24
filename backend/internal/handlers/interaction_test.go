package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/owner"
)

// failing is a repository that stores nothing.
type failing struct {
	titleActions
	scoringProfiles
	err error
}

func (f failing) RateTitle(context.Context, string, string, int, string, float64) error { return f.err }
func (f failing) SaveTitle(context.Context, string, string, int, string) error          { return f.err }
func (f failing) UnsaveTitle(context.Context, string, string, int, string) error        { return f.err }
func (f failing) DismissTitle(context.Context, string, string, int, string) error       { return f.err }
func (f failing) UpsertScoringProfile(context.Context, string, models.ScoringProfile) error {
	return f.err
}

// The app renews its sign-in after a 401 and repeats the request. After any other error it does not.
func TestWithoutAnOwnerAnActionIsUnauthorized(t *testing.T) {
	for want, err := range map[int]error{
		http.StatusUnauthorized:        fmt.Errorf("store action: %w", owner.ErrGone),
		http.StatusInternalServerError: errors.New("the database is away"),
	} {
		actions, profiles := &InteractionHandler{repo: failing{err: err}}, &ScoringHandler{repo: failing{err: err}}
		devices := NewPushTokenHandler(&fakePushStore{err: err})
		for name, handler := range map[string]http.HandlerFunc{
			"rate": actions.Rate, "save": actions.Save, "unsave": actions.Unsave, "dismiss": actions.Dismiss,
			"profile": profiles.SetScoringProfile, "device": devices.RegisterPushToken,
		} {
			req := httptest.NewRequest("POST", "/", strings.NewReader(`{"tmdb_id":949,"media_type":"movie","rating":"like","preset":"cinephile",
				"token":"ExponentPushToken[abc]","platform":"ios","country":"GB"}`))
			rec := httptest.NewRecorder()
			handler(rec, req.WithContext(auth.WithOwner(req.Context(), "ann", "", false)))
			if rec.Code != want {
				t.Errorf("%s after %q: status %d, want %d", name, err, rec.Code, want)
			}
		}
	}
}

func TestEveryActionClearsWhatWasRecommended(t *testing.T) {
	redis, ctx := valkey(t), context.Background()
	h := &InteractionHandler{repo: failing{}, redis: redis} // without an error every action is stored
	for name, handler := range map[string]http.HandlerFunc{"rate": h.Rate, "save": h.Save, "unsave": h.Unsave, "dismiss": h.Dismiss} {
		ann, bob := uuid.NewString(), uuid.NewString()
		left := func(owner string) (n int) {
			for _, key := range []string{"cinova:rec:" + owner + ":US", "cinova:rec:" + owner + ":home:US"} {
				if value, err := redis.Get(ctx, key); err != nil {
					t.Fatal(err)
				} else if value != "" {
					n++
				}
			}
			return n
		}
		for _, owner := range []string{ann, bob} {
			must(t, redis.Set(ctx, "cinova:rec:"+owner+":US", "films", time.Minute))
			must(t, redis.Set(ctx, "cinova:rec:"+owner+":home:US", "rows", time.Minute))
		}
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"tmdb_id":949,"media_type":"movie","rating":"like"}`))
		rec := httptest.NewRecorder()
		handler(rec, req.WithContext(auth.WithOwner(ctx, ann, "", false)))
		if rec.Code != http.StatusOK || left(ann) != 0 || left(bob) != 2 {
			t.Errorf("%s: status %d, %d left of the person, %d of 2 of somebody else", name, rec.Code, left(ann), left(bob))
		}
	}
}

// saved is a repository with so many titles on every watchlist.
type saved struct {
	titleActions
	titles int
}

func (s saved) GetWatchlist(context.Context, string) ([]models.Movie, error) {
	movies := []models.Movie{}
	for id := range s.titles {
		movies = append(movies, film(int64(id+1), ""))
	}
	return movies, nil
}

func TestWatchlistPages(t *testing.T) {
	for _, tc := range []struct {
		titles             int
		query              string
		first, last, total int
	}{
		{0, "", 0, 0, 0},
		{3, "", 1, 3, 3},
		{45, "", 1, 20, 45},
		{45, "page=3", 41, 45, 45},
		{45, "page=2&limit=40", 41, 45, 45},
		{40, "page=3", 0, 0, 40},
		{45, "page=9223372036854775807&limit=9223372036854775807", 0, 0, 45},
	} {
		rec := httptest.NewRecorder()
		(&InteractionHandler{repo: saved{titles: tc.titles}}).GetWatchlist(rec, httptest.NewRequest("GET", "/?"+tc.query, nil))
		var body struct {
			Results []models.Movie
			Total   int
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Results == nil {
			t.Fatalf("%d titles, %q: %v, %s", tc.titles, tc.query, err, rec.Body) // null is no list
		}
		first, last := 0, 0
		if n := len(body.Results); n > 0 {
			first, last = int(body.Results[0].TMDBID), int(body.Results[n-1].TMDBID)
		}
		if first != tc.first || last != tc.last || body.Total != tc.total {
			t.Errorf("%d titles, %q: %d to %d of %d", tc.titles, tc.query, first, last, body.Total)
		}
	}
}

func TestAGuestActsAsASession(t *testing.T) {
	for anonymous, want := range map[bool][2]string{true: {"phone", "Session"}, false: {"ann", "User"}} {
		req := httptest.NewRequest("POST", "/", nil)
		id, kind := ownerInfo(req.WithContext(auth.WithOwner(req.Context(), "ann", "phone", anonymous)))
		if got := [2]string{id, kind}; got != want {
			t.Errorf("anonymous %v: %v, want %v", anonymous, got, want)
		}
	}
}

func TestActionsNeedATitle(t *testing.T) {
	h := &InteractionHandler{} // without a repository: a request that got through would panic
	for name, handler := range map[string]http.HandlerFunc{"rate": h.Rate, "save": h.Save, "unsave": h.Unsave, "dismiss": h.Dismiss} {
		for _, title := range []string{
			`"tmdb_id":949`,
			`"tmdb_id":949,"media_type":""`,
			`"tmdb_id":949,"media_type":"tvshow"`,
			`"tmdb_id":949,"media_type":"Movie"`,
			`"tmdb_id":0,"media_type":"movie"`,
			`"media_type":"tv"`,
		} {
			rec := httptest.NewRecorder()
			handler(rec, httptest.NewRequest("POST", "/", strings.NewReader(`{`+title+`,"rating":"like"}`)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s of %s: status %d, want 400", name, title, rec.Code)
			}
		}
	}
	for _, mediaType := range []string{"movie", "tv"} {
		if rec := httptest.NewRecorder(); !namesTitle(rec, 949, mediaType) || rec.Body.Len() != 0 {
			t.Errorf("%s was refused: %s", mediaType, rec.Body)
		}
	}
}
