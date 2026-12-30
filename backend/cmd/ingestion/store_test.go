package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/enrichment"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// fakeFilms fails for everything with the name "broken".
type fakeFilms struct{ stored []string }

var errBroken = errors.New("broken")

func (f *fakeFilms) add(name string) error {
	if name == "broken" {
		return errBroken
	}
	f.stored = append(f.stored, name)
	return nil
}

func (f *fakeFilms) UpsertMovie(_ context.Context, m *models.Movie) error { return f.add(m.Title) }
func (f *fakeFilms) UpsertMovieAward(_ context.Context, _ int64, a models.Award) error {
	return f.add(a.AwardName)
}
func (f *fakeFilms) UpsertInfluenceRelationship(_ context.Context, director, _ string) error {
	return f.add(director)
}

// Points for awards and influence are part of the score (ADR 0004), so a load that could not
// store them must not look complete.
func TestAFailedAwardOrInfluenceIsAFailure(t *testing.T) {
	ctx := context.Background()
	film := func(title string, awards ...string) *models.Movie {
		m := &models.Movie{Title: title}
		for _, name := range awards {
			m.Awards = append(m.Awards, models.Award{AwardName: name})
		}
		return m
	}
	for name, c := range map[string]struct {
		film  *models.Movie
		fails bool
	}{
		"all stored":  {film("Heat", "Oscar", "Lion"), false},
		"no awards":   {film("Heat"), false},
		"film broken": {film("broken", "Oscar"), true},
		"one award":   {film("Heat", "Oscar", "broken"), true},
	} {
		if err := storeMovie(ctx, &fakeFilms{}, c.film); errors.Is(err, errBroken) != c.fails {
			t.Errorf("%s: %v", name, err)
		}
	}

	repo := &fakeFilms{}
	pairs := []wikidata.InfluenceWithLabels{{DirectorName: "Mann"}, {DirectorName: "broken"}, {DirectorName: "Leone"}}
	if err := storeInfluences(ctx, repo, pairs[:1]); err != nil {
		t.Error(err)
	}
	if err := storeInfluences(ctx, repo, pairs); !errors.Is(err, errBroken) {
		t.Errorf("a failed influence: %v", err)
	}
}

// Films and shows go through the enrichment in ways of their own. The try must be stored for both,
// or the next call would take the same titles again.
func TestEnrichmentRemembersTheTitlesItTried(t *testing.T) {
	address := os.Getenv("TEST_DATABASE_URL")
	if address == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pg, err := store.NewPostgresStore(ctx, address)
	must(err)
	defer pg.Close()
	repo, id := graph.NewRepository(pg.Pool()), time.Now().UnixNano()
	must(repo.UpsertMovie(ctx, &models.Movie{TMDBID: id, Title: "Heat", Overview: "Thieves"}))
	must(repo.UpsertTVShow(ctx, &models.TVShow{TMDBID: id, Name: "Heat", Overview: "Thieves"}))
	open := func() (n int) {
		t.Helper()
		must(pg.Pool().QueryRow(ctx, `SELECT count(*) FROM titles WHERE tmdb_id = $1 AND enrich_tried_at IS NULL`, id).Scan(&n))
		return n
	}

	status, calls := http.StatusServiceUnavailable, 0
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"results\":[]}"}}]}`)
	}))
	defer model.Close()
	client := enrichment.NewClient(model.URL, "", "model", http.DefaultTransport)

	// The model is down: the titles are new again, and do not wait for days
	for name, run := range map[string]func(context.Context, *enrichment.Client, *graph.Repository, int) error{"films": runEnrichOnly, "shows": runEnrichOnlyTV} {
		if err := run(ctx, client, repo, 0); !errors.Is(err, enrichment.ErrNoAnswer) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := open(); n != 2 || calls != 2 {
		t.Errorf("no answer: %d of 2 titles are open after %d calls", n, calls)
	}

	// It answers, but without a text for them
	status, calls = http.StatusOK, 0
	must(runEnrichOnly(ctx, client, repo, 0))
	must(runEnrichOnlyTV(ctx, client, repo, 0))
	if n := open(); n != 0 || calls != 2 {
		t.Errorf("no text: %d titles are open after %d calls, want 0 after 2", n, calls)
	}
}
