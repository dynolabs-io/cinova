package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"golang.org/x/time/rate"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/scoring"
	"github.com/dynolabs-io/cinova/backend/internal/store"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

func answer(r *http.Request, status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// titles is TMDB with any film and show, and Wikipedia without articles. Another host is asked by
// the given transport.
func titles(average float64, others transport) transport {
	return func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.themoviedb.org":
			return answer(r, http.StatusOK, fmt.Sprintf(`{"id":%s,"title":"Heat","name":"Heat","vote_average":%g,"vote_count":9000,"external_ids":{"wikidata_id":"Q1"}}`, path.Base(r.URL.Path), average))
		case "www.wikidata.org":
			return answer(r, http.StatusOK, `{"entities":{}}`)
		}
		return others(r)
	}
}

// critics is what Wikidata knows about every title: 87 % at Rotten Tomatoes, and an award.
func critics(r *http.Request) (*http.Response, error) {
	question, row := r.URL.Query().Get("query"), ""
	switch {
	case strings.Contains(question, "P444"):
		row = `{"score":{"value":"87%"},"reviewerLabel":{"value":"Rotten Tomatoes"}}`
	case strings.Contains(question, "P166"):
		row = `{"award":{"type":"uri","value":"http://www.wikidata.org/entity/Q102427"},"awardLabel":{"value":"Academy Award for Best Picture"}}`
	}
	return answer(r, http.StatusOK, `{"results":{"bindings":[`+row+`]}}`)
}

// down is Wikidata during an outage that only concerns questions with the given property.
func down(property string) transport {
	return func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Query().Get("query"), property) {
			return answer(r, http.StatusServiceUnavailable, "down")
		}
		return critics(r)
	}
}

// testCatalogue is the test database. The titles with these numbers are deleted after the test.
func testCatalogue(t *testing.T, ids ...int) (*store.PostgresStore, *graph.Repository) {
	address := os.Getenv("TEST_DATABASE_URL")
	if address == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	pg, err := store.NewPostgresStore(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pg.Pool().Exec(context.Background(), `DELETE FROM titles WHERE tmdb_id = ANY($1)`, ids); err != nil {
			t.Error(err)
		}
		pg.Close()
	})
	return pg, graph.NewRepository(pg.Pool())
}

// Without critics and awards a title has another score. It must not get that one because Wikidata
// is down, but it must when Wikidata knows nothing about it.
func TestAnOutageOfWikidataKeepsTheScore(t *testing.T) {
	known := int(time.Now().UnixNano())
	fresh, partly := known+1, known+2
	pg, repo := testCatalogue(t, known, fresh, partly)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// load loads a film and a show, and returns the score of each: without influence, and all of it
	load := func(id int, average float64, wikidataIs transport) (scores [4]float64) {
		t.Helper()
		replaceNetwork(t, titles(average, wikidataIs))
		films, wiki := tmdb.NewClient("key"), newWikiLoad(wikidata.NewClient())
		film, err := fetchMovie(ctx, films, wiki, id, "US")
		must(err)
		must(storeMovie(ctx, repo, film))
		show, err := fetchTVShow(ctx, films, wiki, id, "US")
		must(err)
		must(repo.UpsertTVShow(ctx, show))
		for i, mediaType := range []string{"movie", "tv"} {
			var stored float64
			must(pg.Pool().QueryRow(ctx, `SELECT base_score, cinova_score, vote_average FROM titles WHERE media_type = $1 AND tmdb_id = $2`, mediaType, id).
				Scan(&scores[2*i], &scores[2*i+1], &stored))
			if stored != average {
				t.Errorf("%s: the average is %g, want %g", mediaType, stored, average)
			}
		}
		return scores
	}
	withoutCritics := func(average float64) float64 {
		return scoring.ComputeFullScore(scoring.ScoreParams{VoteAverage: average, VoteCount: 9000, CriticScore: -1, AwardScore: 0.5}, scoring.DefaultWeights())
	}

	complete := load(known, 8, critics)
	_, err := pg.Pool().Exec(ctx, `UPDATE titles SET prestige_points = 5, cinova_score = base_score + 5 WHERE tmdb_id = $1`, known)
	must(err)
	before := load(known, 8, critics)
	for _, property := range []string{"P444", "P166", "P1411", ""} {
		if during := load(known, 9, down(property)); during != before {
			t.Errorf("without answers about %q: %v, want %v", property, during, before)
		}
	}
	if after := load(known, 9, critics); after[0] <= before[0] || after[1] != after[0]+5 || after[2] <= before[2] || after[3] != after[2]+5 {
		t.Errorf("after the outage: %v, before %v", after, before)
	}
	nothing := func(r *http.Request) (*http.Response, error) {
		return answer(r, http.StatusOK, `{"results":{"bindings":[]}}`)
	}
	if got, score := load(known, 9, nothing), withoutCritics(9); got != [4]float64{score, score + 5, score, score + 5} {
		t.Errorf("when Wikidata does not know them: %v, want %g", got, score)
	}
	if got, score := load(fresh, 8, down("")), withoutCritics(8); got != [4]float64{score, score, score, score} {
		t.Errorf("new titles: %v, want %g", got, score)
	}
	if got := load(partly, 8, down("P1411")); got != complete {
		t.Errorf("new titles, only the nominations are missing: %v, want %v", got, complete)
	}
	var critic, awards int
	must(pg.Pool().QueryRow(ctx, `SELECT rt_score::int, (SELECT count(*) FROM title_awards a WHERE a.tmdb_id = t.tmdb_id)
		FROM titles t WHERE media_type = 'movie' AND tmdb_id = $1`, partly).Scan(&critic, &awards))
	if critic != 87 || awards != 1 {
		t.Errorf("a new film without nominations: critics %d, %d awards", critic, awards)
	}
}

// logOf returns what the program logs meanwhile.
func logOf(do func()) string {
	var out bytes.Buffer
	before := log.Logger
	defer func() { log.Logger = before }()
	log.Logger = zerolog.New(zerolog.SyncWriter(&out))
	do()
	return out.String()
}

// Every load says once per title why there is no answer, and at its end for how many.
func TestALoadTellsWhatIsMissing(t *testing.T) {
	first := int(time.Now().UnixNano())
	_, repo := testCatalogue(t, first, first+1)
	ctx, films, wiki, limiter := context.Background(), tmdb.NewClient("key"), wikidata.NewClient(), rate.NewLimiter(rate.Inf, 1)
	name := fmt.Sprintf("test %d", first)
	defer func() {
		if err := repo.ForgetLoads(ctx, []string{name}); err != nil {
			t.Error(err)
		}
	}()

	outage := titles(8, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "files.tmdb.org" {
			return down("")(r)
		}
		var list bytes.Buffer
		file := gzip.NewWriter(&list)
		fmt.Fprintf(file, "{\"id\":%d,\"popularity\":9}\n{\"id\":%d,\"popularity\":9}\n", first, first+1)
		if err := file.Close(); err != nil {
			return nil, err
		}
		return answer(r, http.StatusOK, list.String())
	})
	replaceNetwork(t, func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Path, "/trending/") {
			return outage(r)
		}
		if r.URL.Query().Get("page") != "1" {
			return answer(r, http.StatusOK, `{"results":[]}`)
		}
		return answer(r, http.StatusOK, fmt.Sprintf(`{"results":[{"id":%d},{"id":%d}]}`, first, first+1))
	})

	for end, load := range map[string]func() error{
		"all movies stored":           func() error { return runFullIngestion(ctx, films, repo, wiki, "US", 9000, 1, limiter, name, true) },
		"all TV shows stored":         func() error { return runFullTVIngestion(ctx, films, wiki, repo, "US", 9000, 1, limiter, name, true) },
		"delta movie ingest complete": func() error { return runDeltaIngestion(ctx, films, repo, wiki, "US", limiter) },
		"delta TV ingest complete":    func() error { return runDeltaTVIngestion(ctx, films, wiki, repo, "US", limiter) },
	} {
		var err error
		out := logOf(func() { err = load() })
		if err != nil && !strings.Contains(err.Error(), "influences between directors") { // they come from Wikidata too
			t.Errorf("%s: %v", end, err)
		}
		warnings, told := 0, false
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, `"level":"warn"`) && strings.Contains(line, `"critics":"review scores of Q1: sparql returned status 503`) {
				warnings++
			}
			told = told || strings.Contains(line, end) && strings.Contains(line, `"processed":2,`) && strings.Contains(line, `"without_wikidata":2,`)
		}
		if warnings != 2 || !told {
			t.Errorf("%s: %d warnings, told at the end: %t\n%s", end, warnings, told, out)
		}
	}

	// A title with too few votes is not stored, so nobody is asked about it.
	for name, load := range map[string]func() error{
		"films": func() error { return runFullIngestion(ctx, films, repo, wiki, "US", 9001, 1, limiter, name, true) },
		"shows": func() error { return runFullTVIngestion(ctx, films, wiki, repo, "US", 9001, 1, limiter, name, true) },
	} {
		if out := logOf(func() { _ = load() }); strings.Contains(out, "no answer") || !strings.Contains(out, `"skipped":2`) {
			t.Errorf("%s with too few votes: %s", name, out)
		}
	}
}

func TestALoadWaitsForCritics(t *testing.T) {
	for name, c := range map[string]struct {
		refused    int
		retryAfter string
		runEnds    time.Duration
		asked      int
		takes      time.Duration
		err        string
	}{
		"not when nobody says so":   {0, "", time.Minute, 3, 0, "<nil>"},
		"a second":                  {1, "1", time.Minute, 4, time.Second, "<nil>"},
		"an hour is too long":       {1, "3600", time.Minute, 1, 0, "not asked, because an earlier question got no answer: review scores of Q1: query.wikidata.org answers with status 429"},
		"the run ends meanwhile":    {1, "3", 200 * time.Millisecond, 1, 0, "deadline exceeded"},
		"it does not wait for ever": {99, "0", time.Minute, 2, 0, "review scores of Q1: query.wikidata.org answers with status 429"},
	} {
		t.Run(name, func(t *testing.T) {
			_, asked := busyWiki(t, c.refused, c.retryAfter)
			wiki := newWikiLoad(wikidata.NewClient())
			ctx, cancel := context.WithTimeout(context.Background(), c.runEnds)
			defer cancel()
			start := time.Now()
			_, err := wiki.critics(ctx, "Q1")
			if took := time.Since(start); !strings.Contains(fmt.Sprint(err), c.err) || *asked != c.asked || took < c.takes || took > c.takes+2*time.Second {
				t.Errorf("%v, asked %d times in %s", err, *asked, took)
			}
		})
	}
}

// What Wikidata tells one worker counts for all, but not for the plots, which come from others.
func TestARefusalCountsForAllWorkers(t *testing.T) {
	ctx, wiki := context.Background(), newWikiLoad(wikidata.NewClient())
	busy := &wikidata.BusyError{Host: "query.wikidata.org", After: time.Second}
	if err := wiki.forCritics.ask(ctx, 0, time.Minute, func(context.Context) error { return busy }); err != busy {
		t.Error(err)
	}
	refused := time.Now()
	asked := make(chan string, 100)
	replaceNetwork(t, func(r *http.Request) (*http.Response, error) {
		if time.Since(refused) < 900*time.Millisecond {
			asked <- r.URL.Host
		}
		return answer(r, http.StatusOK, `{"entities":{},"results":{"bindings":[]}}`)
	})
	var others sync.WaitGroup
	for range workers {
		others.Add(1)
		go func() {
			defer others.Done()
			if _, err := wiki.critics(ctx, "Q1"); err != nil {
				t.Error(err)
			}
		}()
	}
	if _, err := wiki.plot(ctx, "Q1"); err != nil {
		t.Error(err)
	}
	others.Wait()
	close(asked)
	if early := len(asked); early != 1 || <-asked != "www.wikidata.org" {
		t.Errorf("%d questions before the second was over", early)
	}
	if waited := wiki.forCritics.waited; waited < 900*time.Millisecond || waited > time.Second {
		t.Errorf("each worker waited %s", waited)
	}
}

func TestWhenATitleWaits(t *testing.T) {
	const wait, goWithout = "wait", "go without"
	for name, c := range map[string]struct {
		quiet, lost, waited time.Duration // quiet from now on
		longest             time.Duration
		want                string
	}{
		"nothing happened":              {-time.Hour, 0, 0, longestWait, "ask"},
		"the breather is over":          {-time.Second, patience + time.Second, 0, longestWait, "ask"},
		"the load waited a lot":         {-time.Second, 0, time.Hour, longestWait, "ask"},
		"a minute":                      {time.Minute, 0, 0, longestWait, wait},
		"what Wikidata was seen to ask": {119 * time.Second, 0, 0, longestWait, wait},
		"three minutes":                 {3 * time.Minute, 0, 0, longestWait, goWithout},
		"a plot":                        {time.Second, 0, 0, 0, goWithout},
		"it hangs":                      {time.Minute, patience + time.Second, 0, longestWait, goWithout},
		"it was slow":                   {time.Minute, patience - time.Second, 0, longestWait, wait},
		"nearly half of the hour":       {time.Minute, 0, 31 * time.Minute, longestWait, wait},
		"more than half of the hour":    {time.Minute, 0, 33 * time.Minute, longestWait, goWithout},
	} {
		s := source{began: time.Now().Add(-time.Hour), quiet: time.Now().Add(c.quiet), lost: c.lost, waited: c.waited, why: errBroken}
		pause, err := s.pause(c.longest)
		got := "ask"
		switch {
		case err != nil && strings.Contains(err.Error(), errBroken.Error()):
			got = goWithout
		case err != nil:
			got = err.Error()
		case pause > c.quiet-time.Second && pause <= c.quiet:
			got = wait
		case pause != 0:
			got = pause.String()
		}
		counted := s.waited - c.waited
		if got != c.want || (counted > 0) != (got == wait) || counted > max(c.quiet/workers, 0) {
			t.Errorf("%s: %s, want %s, counted %s", name, got, c.want, counted)
		}
	}
}

// A load goes on without a source that hangs, and asks again later.
func TestWhenALoadStopsAsking(t *testing.T) {
	busy := func(after time.Duration) error { return fmt.Errorf("awards: %w", &wikidata.BusyError{After: after}) }
	for name, c := range map[string]struct {
		lost, quiet time.Duration // before the question
		answer      error
		want, still time.Duration // nobody asks for so long, and what is lost at least
	}{
		"an answer":                      {patience + time.Second, -time.Second, nil, 0, 0},
		"no answer":                      {0, -time.Hour, errBroken, 0, 10 * time.Millisecond},
		"a few titles without an answer": {patience - time.Second, -time.Hour, errBroken, 0, patience - time.Second},
		"a minute in vain":               {patience, -time.Hour, errBroken, 5 * time.Minute, patience},
		"in vain after the breather":     {patience + time.Second, -time.Second, errBroken, 5 * time.Minute, patience},
		"too many questions":             {0, -time.Hour, busy(time.Minute), time.Minute, 0},
		"both, for an hour":              {patience, -time.Hour, busy(time.Hour), time.Hour, patience},
		"both, for a minute":             {patience, -time.Hour, busy(time.Minute), 5 * time.Minute, patience},
	} {
		s := source{began: time.Now(), lost: c.lost, quiet: time.Now().Add(c.quiet)}
		err := s.ask(context.Background(), 0, time.Minute, func(context.Context) error {
			time.Sleep(10 * time.Millisecond)
			return c.answer
		})
		if quiet := max(time.Until(s.quiet), 0); err != c.answer || s.why != c.answer || (quiet-c.want).Abs() > time.Second {
			t.Errorf("%s: %v, nobody asks for %s, want %s", name, err, quiet, c.want)
		}
		if s.lost < c.still || c.answer == nil && s.lost != 0 {
			t.Errorf("%s: lost %s", name, s.lost)
		}
	}

	// A worker that is told a shorter time does not end the longer one
	s := source{}
	_ = s.ask(context.Background(), 0, time.Minute, func(context.Context) error {
		s.quiet = time.Now().Add(time.Hour)
		return busy(time.Minute)
	})
	if quiet := time.Until(s.quiet); quiet < 59*time.Minute {
		t.Errorf("nobody asks for %s", quiet)
	}
}

func TestATitleWithoutAnswers(t *testing.T) {
	for name, c := range map[string]struct {
		critics, plots bool // whether they are asked
		asked          int  // three questions for the critics, one for the plot
	}{
		"both answer": {true, true, 4},
		"no critics":  {false, true, 1},
		"no plot":     {true, false, 3},
		"neither":     {false, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			_, asked := busyWiki(t, 0, "")
			wiki := newWikiLoad(wikidata.NewClient())
			if !c.critics {
				wiki.forCritics.quiet, wiki.forCritics.why = time.Now().Add(time.Hour), errBroken
			}
			if !c.plots {
				wiki.forPlots.quiet, wiki.forPlots.why = time.Now().Add(time.Minute), errBroken
			}
			var complete bool
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // nobody waits here
			defer cancel()
			out := logOf(func() { _, complete, _ = wiki.about(ctx, 1, "Q1") })
			if *asked != c.asked || complete != c.critics || (wiki.unanswered.Load() == 0) != c.critics {
				t.Errorf("asked %d times, complete %t, %d titles without critics", *asked, complete, wiki.unanswered.Load())
			}
			for what, answered := range map[string]bool{`"critics":"not asked`: c.critics, `"plot":"not asked`: c.plots} {
				if strings.Contains(out, what) == answered {
					t.Errorf("%s: %s", what, out)
				}
			}
			if lines := strings.Count(out, `"level":"warn"`); (lines == 1) == (c.critics && c.plots) || lines > 1 {
				t.Errorf("%d warnings: %s", lines, out)
			}
		})
	}
}

func TestALoadAsksWithALimit(t *testing.T) {
	limits := map[string]time.Duration{"query.wikidata.org": 15 * time.Second, "www.wikidata.org": 30 * time.Second}
	asked := 0
	replaceNetwork(t, func(r *http.Request) (*http.Response, error) {
		asked++
		if limit, ok := r.Context().Deadline(); !ok || time.Until(limit) > limits[r.URL.Host] {
			t.Errorf("%s has time until %s", r.URL.Host, limit)
		}
		return answer(r, http.StatusOK, `{"entities":{},"results":{"bindings":[]}}`)
	})
	newWikiLoad(wikidata.NewClient()).about(context.Background(), 1, "Q1")
	if asked != 4 {
		t.Errorf("asked %d times", asked)
	}
}
