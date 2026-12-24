package main

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// plots holds films by their Wikidata ID, the most popular first.
type plots struct {
	open   []string
	stored map[string]string
}

func (s *plots) GetMoviesWithoutPlot(_ context.Context, limit int) ([]models.Movie, error) {
	var out []models.Movie
	for i, id := range s.open {
		if s.stored[id] == "" && len(out) < limit {
			out = append(out, models.Movie{TMDBID: int64(i), WikidataID: id})
		}
	}
	return out, nil
}

func (s *plots) UpdateMoviePlotSummary(_ context.Context, i int64, plot string) error {
	s.stored[s.open[i]] = plot
	return nil
}

func TestAnOutageOfWikipediaLeavesTheFilmsOpen(t *testing.T) {
	const none = graph.NoPlot
	for name, c := range map[string]struct {
		open   []string
		stored map[string]string
		fails  bool
	}{
		"all looked for":        {[]string{"found", "none"}, map[string]string{"found": "Plot", "none": none}, false},
		"slow for a moment":     {[]string{"slow 1", "slow 2", "found", "none"}, map[string]string{"slow 1": "Plot", "slow 2": "Plot", "found": "Plot", "none": none}, false},
		"slow now and then":     {[]string{"slow 1", "slow 2", "none", "slow 3", "found"}, map[string]string{"slow 1": "Plot", "slow 2": "Plot", "slow 3": "Plot", "found": "Plot", "none": none}, false},
		"one without an answer": {[]string{"down", "found", "none"}, map[string]string{"found": "Plot", "none": none}, true},
		"Wikipedia is down":     {[]string{"down", "down", "down", "found"}, map[string]string{}, true},
	} {
		s, asked := &plots{open: c.open, stored: map[string]string{}}, map[string]int{}
		err := runPlotRecovery(context.Background(), s, func(_ context.Context, id string) (string, error) {
			asked[id]++
			switch {
			case id == "down", strings.HasPrefix(id, "slow") && asked[id] == 1:
				return "", context.DeadlineExceeded
			case id == "none":
				return "", nil
			}
			return "Plot", nil
		})
		if errors.Is(err, context.DeadlineExceeded) != c.fails || (err != nil) != c.fails || !maps.Equal(s.stored, c.stored) {
			t.Errorf("%s: stored %v, error %v", name, s.stored, err)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A load must go on when Wikipedia is slow, and must not wait for it twice.
func TestALoadGoesOnWithoutWikipedia(t *testing.T) {
	asked := map[string]int{}
	before := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = before })
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		asked[r.URL.Host+r.URL.Path]++
		if r.URL.Host != "api.themoviedb.org" {
			return nil, context.DeadlineExceeded
		}
		body := `{"id":949,"title":"Heat","name":"Heat","external_ids":{"wikidata_id":"Q1"}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	ctx, films, wiki := context.Background(), tmdb.NewClient("key"), wikidata.NewClient()

	film, err := fetchMovie(ctx, films, wiki, 949, "US")
	if err != nil || film.Title != "Heat" || film.PlotSummary != "" {
		t.Errorf("film: %+v, %v", film, err)
	}
	show, err := fetchTVShow(ctx, films, wiki, 949, "US")
	if err != nil || show.Name != "Heat" || show.PlotSummary != "" {
		t.Errorf("show: %+v, %v", show, err)
	}
	if n := asked["www.wikidata.org/w/api.php"]; n != 2 {
		t.Errorf("asked %d times for the articles of a film and a show", n)
	}
}
