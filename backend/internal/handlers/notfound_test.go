package handlers

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// Anybody can ask for a number that does not exist. That is no error of ours, and must not look
// like one in the log. Needs a disposable database in TEST_DATABASE_URL.
func TestOnlyAFailureIsAnErrorInTheLog(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	pg, err := store.NewPostgresStore(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	var written bytes.Buffer
	before := log.Logger
	log.Logger = zerolog.New(&written)
	t.Cleanup(func() { log.Logger = before })

	repo := graph.NewRepository(pg.Pool())
	movies, people := NewMovieHandler(repo, nil), NewPersonHandler(repo)
	router := chi.NewRouter()
	router.Get("/movie/{id}", movies.GetMovie)
	router.Get("/tv/{id}", movies.GetTV)
	router.Get("/person/{id}", people.GetPerson)
	router.Get("/award/{wikidata_id}/winners", movies.GetAwardWinners)

	ask := func(path string, want int, logged string) {
		t.Helper()
		written.Reset()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want {
			t.Errorf("%s: status %d, want %d", path, w.Code, want)
		}
		if got := written.String(); logged == "" && got != "" || !strings.Contains(got, logged) {
			t.Errorf("%s: the log says %q, want %q", path, got, logged)
		}
	}
	ask("/movie/-1", http.StatusNotFound, "")
	ask("/tv/-1", http.StatusNotFound, "")
	ask("/person/-1", http.StatusNotFound, "")
	ask("/award/Q-1/winners", http.StatusNotFound, "")
	pg.Close()
	ask("/movie/-1", http.StatusInternalServerError, `"message":"GetMovie"`)
	ask("/tv/-1", http.StatusInternalServerError, `"message":"GetTV"`)
	ask("/person/-1", http.StatusInternalServerError, `"message":"GetPerson"`)
	ask("/award/Q-1/winners", http.StatusInternalServerError, `"message":"GetAwardWinners"`)
}
