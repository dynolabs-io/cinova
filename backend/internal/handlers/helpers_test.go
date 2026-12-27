package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// valkey connects to the disposable Valkey in TEST_REDIS_URL. The tests are skipped without it.
func valkey(t *testing.T) *store.RedisStore {
	t.Helper()
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL is not set")
	}
	r, err := store.NewRedisStore(context.Background(), url)
	must(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestPageOf(t *testing.T) {
	for query, want := range map[string][2]int{
		"":                                   {1, 20},
		"page=3&limit=7":                     {3, 7},
		"limit=100":                          {1, 100},
		"limit=101":                          {1, 100},
		"limit=0&page=0":                     {1, 20},
		"limit=-1&page=-1":                   {1, 20},
		"limit=all&page=last":                {1, 20},
		"limit=9223372036854775807":          {1, 100},
		"page=9223372036854775807&limit=100": {maxPage, 100}, // a page before the first one is an error of the database
	} {
		page, size := pageOf(httptest.NewRequest("GET", "/?"+query, nil))
		if got := [2]int{page, size}; got != want {
			t.Errorf("%q: %v, want %v", query, got, want)
		}
	}
}

// limits keeps how many films the handler asked for. There are none.
type limits struct{ asked []int }

func (l *limits) GetRecommendations(_ context.Context, _, _ string, limit int) ([]models.Movie, error) {
	l.asked = append(l.asked, limit)
	return []models.Movie{}, nil
}

func (l *limits) GetTrending(_ context.Context, _ string, limit int) ([]models.Movie, error) {
	l.asked = append(l.asked, limit)
	return []models.Movie{}, nil
}

func (l *limits) GetSimilar(_ context.Context, mediaType string, seedID int64, _, _ string, limit int) ([]graph.SimilarMovie, error) {
	l.asked = append(l.asked, limit)
	return []graph.SimilarMovie{{Movie: models.Movie{MediaType: mediaType, TMDBID: seedID + 1}, Shared: []string{"Crime"}}}, nil
}

func TestSimilarTitles(t *testing.T) {
	films := &limits{}
	router := chi.NewRouter()
	router.Get("/tv/{id}/similar", (&RecommendHandler{repo: films}).GetSimilar("tv"))
	ask := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code, rec.Body.String()
	}
	if code, body := ask("/tv/1396/similar?limit=30000"); code != http.StatusOK || films.asked[0] != 100 ||
		!strings.Contains(body, `"media_type":"tv"`) || !strings.Contains(body, `"tmdb_id":1397`) || strings.Contains(body, "Shared") {
		t.Errorf("like a show: %d, asked for %v, %s", code, films.asked, body)
	}
	if code, body := ask("/tv/x/similar"); code != http.StatusBadRequest {
		t.Errorf("no number: %d, %s", code, body)
	}
}

func TestNoListIsLongerThanAHundred(t *testing.T) {
	redis, ctx := valkey(t), context.Background()
	country := uuid.NewString() // so that no other test has something in the cache
	movies := NewMovieHandler(nil, redis)
	for key, handler := range map[string]http.HandlerFunc{
		"cinova:trending:" + country + ":100":  movies.GetTrending,
		"cinova:popular:" + country + ":100:1": movies.GetPopular,
	} {
		must(t, redis.Set(ctx, key, "a hundred films", time.Minute))
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest("GET", "/?limit=30000&country="+country, nil)) // without a repository: another list would panic
		if rec.Body.String() != "a hundred films" {
			t.Errorf("%s: %s", key, rec.Body)
		}
	}

	far := "/?page=9223372036854775807&limit=30000&country=" + country
	must(t, redis.Set(ctx, mosaicCacheKey(country, maxPage, 50, models.DiscoverFilter{}), "fifty films", time.Minute))
	mosaic := httptest.NewRecorder()
	movies.GetDiscoverMosaic(mosaic, httptest.NewRequest("GET", far, nil))
	if mosaic.Body.String() != "fifty films" {
		t.Errorf("discover: %s", mosaic.Body)
	}

	films := &limits{}
	req := httptest.NewRequest("GET", "/?limit=30000&country="+country, nil).WithContext(auth.WithOwner(ctx, uuid.NewString(), "", false))
	rec := httptest.NewRecorder()
	(&RecommendHandler{repo: films, redis: redis}).GetRecommendations(rec, req)
	if len(films.asked) != 2 || films.asked[0] != 100 || films.asked[1] != 100 || !strings.Contains(rec.Body.String(), `"results":[]`) {
		t.Errorf("recommendations: asked for %v, %s", films.asked, rec.Body)
	}
	for limit, cache := range map[int]string{1: "MISS", 100: "HIT"} { // a cached hundred is no answer for one
		rec = httptest.NewRecorder()
		again := httptest.NewRequest("GET", fmt.Sprintf("/?limit=%d&country=%s", limit, country), nil)
		(&RecommendHandler{repo: films, redis: redis}).GetRecommendations(rec, again.WithContext(req.Context()))
		if got := rec.Header().Get("X-Cache"); got != cache {
			t.Errorf("recommendations, %d after a hundred: %q, want %s", limit, got, cache)
		}
	}
}

// gone is the connection of a person who has left.
type gone struct{ http.ResponseWriter }

func (gone) Write([]byte) (int, error) { return 0, errors.New("connection reset by peer") }

func TestOnlyAnAnswerWeCannotMakeIsAFailure(t *testing.T) {
	var written bytes.Buffer
	before := log.Logger
	log.Logger = zerolog.New(&written)
	t.Cleanup(func() { log.Logger = before })

	writeJSON(gone{httptest.NewRecorder()}, http.StatusOK, "answer")
	if written.Len() > 0 {
		t.Errorf("a person who has left is an error in the log: %s", written.String())
	}
	w := httptest.NewRecorder()
	writeJSON(w, http.StatusOK, map[string]string{"a": "<b>"})
	if got, want := w.Body.String(), "{\"a\":\"\\u003cb\\u003e\"}\n"; w.Code != http.StatusOK || got != want {
		t.Errorf("status %d, %q, want %q", w.Code, got, want)
	}
	w = httptest.NewRecorder()
	writeJSON(w, http.StatusOK, func() {})
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "internal_error") || written.Len() == 0 {
		t.Errorf("status %d, %q, the log says %q", w.Code, w.Body.String(), written.String())
	}
}
