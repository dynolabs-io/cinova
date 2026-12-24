package main

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// plots has a letter for each film, the most popular first: p when Wikipedia has a plot, - when it
// has none, and x when nobody answers.
type plots struct {
	films  string
	asked  int
	stored map[int64]string
}

func (s *plots) GetMoviesWithoutPlot(_ context.Context, except []int64, limit int) ([]models.Movie, error) {
	var out []models.Movie
	for i := range int64(len(s.films)) {
		if s.stored[i] == "" && !slices.Contains(except, i) && len(out) < limit {
			out = append(out, models.Movie{TMDBID: i, WikidataID: strconv.FormatInt(i, 10)})
		}
	}
	return out, nil
}

func (s *plots) UpdateMoviePlotSummary(_ context.Context, id int64, plot string) error {
	s.stored[id] = plot
	return nil
}

func (s *plots) find(_ context.Context, wikidataID string) (string, error) {
	s.asked++
	i, _ := strconv.Atoi(wikidataID)
	switch s.films[i] {
	case 'x':
		return "", context.DeadlineExceeded
	case '-':
		return "", nil
	}
	return "Plot", nil
}

func TestFilmsWithoutAnAnswerStayOpen(t *testing.T) {
	many, nine := strings.Repeat("p", 60), strings.Repeat("x", 9)
	for name, c := range map[string]struct {
		films string
		asked int // how many of them, each one once
		fails bool
	}{
		"all looked for":             {"p-", 2, false},
		"some never get an answer":   {many + "x" + many + "x" + many + "x" + many, 243, false},
		"nine one after another":     {nine + "p" + nine + "-" + nine, 29, false},
		"Wikipedia goes down":        {"p" + nine + "x" + many, 11, true},
		"down, and only a few films": {"xxx", 3, true},
	} {
		s, expected := &plots{films: c.films, stored: map[int64]string{}}, map[int64]string{}
		for i, film := range c.films[:c.asked] {
			switch film {
			case 'p':
				expected[int64(i)] = "Plot"
			case '-':
				expected[int64(i)] = graph.NoPlot
			}
		}
		err := runPlotRecovery(context.Background(), s, s.find)
		if errors.Is(err, context.DeadlineExceeded) != c.fails || (err != nil) != c.fails {
			t.Errorf("%s: error %v", name, err)
		}
		if s.asked != c.asked || !maps.Equal(s.stored, expected) {
			t.Errorf("%s: asked %d times, want %d, stored %v", name, s.asked, c.asked, s.stored)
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
