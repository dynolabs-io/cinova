package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// plots has a letter for each film, the most popular first: p when Wikipedia has a plot, - when it
// has none, and x when nobody answers.
type plots struct {
	films  string
	asked  int
	stored map[int64]string
	broken error // of every write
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
	return s.broken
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
		err := runPlotRecovery(context.Background(), s, s.find, 0)
		if errors.Is(err, context.DeadlineExceeded) != c.fails || (err != nil) != c.fails {
			t.Errorf("%s: error %v", name, err)
		}
		if s.asked != c.asked || !maps.Equal(s.stored, expected) {
			t.Errorf("%s: asked %d times, want %d, stored %v", name, s.asked, c.asked, s.stored)
		}
	}
}

func TestAFailedWriteEndsTheRecovery(t *testing.T) {
	s := &plots{films: "pp", stored: map[int64]string{}, broken: errBroken}
	if err := runPlotRecovery(context.Background(), s, s.find, 0); !errors.Is(err, errBroken) || s.asked != 1 {
		t.Errorf("asked %d times, error %v", s.asked, err)
	}
}

// Whoever starts the program sees only its exit code. The test starts itself again as the program,
// in a process where nobody answers.
func TestAFailedRecoveryHasAnExitCode(t *testing.T) {
	if os.Getenv("TEST_AS_PROGRAM") != "" {
		replaceNetwork(t, func(*http.Request) (*http.Response, error) { return nil, errBroken })
		os.Args = []string{"ingestion", "--mode=plot-recovery"}
		main()
		return
	}
	address := os.Getenv("TEST_DATABASE_URL")
	if address == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pg, err := store.NewPostgresStore(ctx, address)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	repo, id := graph.NewRepository(pg.Pool()), time.Now().UnixNano()
	if err := repo.UpsertMovie(ctx, &models.Movie{TMDBID: id, Title: "Heat", WikidataID: "Q1", CinovaSynopsis: "Thieves."}); err != nil {
		t.Fatal(err)
	}
	program := exec.Command(os.Args[0], "-test.run=^TestAFailedRecoveryHasAnExitCode$")
	program.Env = append(os.Environ(), "TEST_AS_PROGRAM=1", "DATABASE_URL="+address, "REDIS_URL=redis://unused", "JWT_SECRET=unused", "AXON_URL=http://unused")
	out, _ := program.CombinedOutput()
	if code := program.ProcessState.ExitCode(); code != 1 || !strings.Contains(string(out), "no film got an answer") {
		t.Errorf("exit code %d: %s", code, out)
	}
	if err := repo.UpdateMoviePlotSummary(ctx, id, graph.NoPlot); err != nil { // no other test shall find it
		t.Error(err)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestALoadKnowsWhenNothingIsOffered(t *testing.T) {
	for offers, want := range map[string]struct {
		country string
		offers  int
	}{
		``:                                  {"", 0},
		`,"watch/providers":{"results":{}}`: {"", 0},
		`,"watch/providers":{"results":{"DE":{"ads":[{"provider_id":73}]}}}`: {"US", 0},
		`,"watch/providers":{"results":{"US":{"ads":[{"provider_id":73}]}}}`: {"US", 1},
	} {
		replaceNetwork(t, func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":949` + offers + `}`)), Request: r}, nil
		})
		ctx, films, wiki := context.Background(), tmdb.NewClient("key"), newWikiLoad(wikidata.NewClient())
		film, err := fetchMovie(ctx, films, wiki, 949, "US")
		if err != nil || film.ProvidersCountry != want.country || len(film.Providers) != want.offers {
			t.Errorf("film with %q: %+v, %v", offers, film, err)
		}
		show, err := fetchTVShow(ctx, films, wiki, 949, "US")
		if err != nil || show.ProvidersCountry != want.country || len(show.Providers) != want.offers {
			t.Errorf("show with %q: %+v, %v", offers, show, err)
		}
	}
}

func replaceNetwork(t *testing.T, by transport) {
	before := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = before })
	http.DefaultTransport = by
}

// busyWiki is a local server in the place of Wikidata, which knows nothing about any film. It
// refuses the first questions and counts all.
func busyWiki(t *testing.T, refused int, retryAfter string) (find findPlot, asked *int) {
	asked = new(int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if *asked++; *asked <= refused {
			w.Header().Set("Retry-After", retryAfter)
			w.WriteHeader(http.StatusTooManyRequests)
		}
		_, _ = io.WriteString(w, `{"entities":{},"results":{"bindings":[]}}`)
	}))
	t.Cleanup(server.Close)
	network := http.DefaultTransport
	replaceNetwork(t, func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = "http", server.Listener.Addr().String()
		return network.RoundTrip(r)
	})
	return wikidata.NewClient().GetWikipediaPlot, asked
}

func TestARecoveryWaitsAsItIsTold(t *testing.T) {
	for name, c := range map[string]struct {
		refused     int
		retryAfter  string
		longestWait time.Duration
		runEnds     time.Duration
		asked       int // for two films
		takes       time.Duration
		err         string
	}{
		"a second":                  {1, "1", time.Minute, time.Minute, 3, time.Second, "<nil>"},
		"an hour is too long":       {1, "3600", time.Millisecond, 5 * time.Second, 3, 0, "<nil>"},
		"the run ends meanwhile":    {1, "3", time.Hour, 200 * time.Millisecond, 1, 0, "deadline exceeded"},
		"it does not wait for ever": {99, "0", time.Minute, time.Minute, 10, 0, "status 429"},
	} {
		t.Run(name, func(t *testing.T) {
			find, asked := busyWiki(t, c.refused, c.retryAfter)
			ctx, cancel := context.WithTimeout(context.Background(), c.runEnds)
			defer cancel()
			start := time.Now()
			err := runPlotRecovery(ctx, &plots{films: "--", stored: map[int64]string{}}, find, c.longestWait)
			if took := time.Since(start); !strings.Contains(fmt.Sprint(err), c.err) || *asked != c.asked || took < c.takes || took > c.takes+2*time.Second {
				t.Errorf("asked %d times in %s, want %d, error %v", *asked, took, c.asked, err)
			}
		})
	}
}

func TestARecoveryAsksWithALimit(t *testing.T) {
	_, _ = findPatiently(context.Background(), func(ctx context.Context, _ string) (string, error) {
		if limit, ok := ctx.Deadline(); !ok || time.Until(limit) > 20*time.Second {
			t.Errorf("a search ends at %s", limit)
		}
		return "", nil
	}, "Q1", time.Minute)
}

func TestALoadDoesNotWaitForAPlot(t *testing.T) {
	_, asked := busyWiki(t, 99, "3600")
	start := time.Now()
	plot, err := newWikiLoad(wikidata.NewClient()).plot(context.Background(), "Q1")
	if plot != "" || err == nil || *asked != 1 || time.Since(start) > 10*time.Second {
		t.Errorf("plot %q, %v, asked %d times in %s", plot, err, *asked, time.Since(start))
	}
}

// A load must go on when Wikidata and Wikipedia are slow, and must not wait for them twice.
func TestALoadGoesOnWithoutWikipedia(t *testing.T) {
	asked := map[string]int{}
	replaceNetwork(t, func(r *http.Request) (*http.Response, error) {
		asked[r.URL.Host+r.URL.Path]++
		if r.URL.Host != "api.themoviedb.org" {
			return nil, context.DeadlineExceeded
		}
		body := `{"id":949,"title":"Heat","name":"Heat","external_ids":{"wikidata_id":"Q1"}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	ctx, films, wiki := context.Background(), tmdb.NewClient("key"), newWikiLoad(wikidata.NewClient())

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
	if n := asked["query.wikidata.org/sparql"]; n != 2 {
		t.Errorf("asked %d times for the critics of a film and a show", n)
	}
}
