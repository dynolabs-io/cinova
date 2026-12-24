package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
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
	fresh := known + 1
	pg, repo := testCatalogue(t, known, fresh)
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

	load(known, 8, critics)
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
		"all movies stored":           func() error { return runFullIngestion(ctx, films, repo, wiki, "US", 1, 1, limiter, name, true) },
		"all TV shows stored":         func() error { return runFullTVIngestion(ctx, films, wiki, repo, "US", 1, 1, limiter, name, true) },
		"delta movie ingest complete": func() error { return runDeltaIngestion(ctx, films, repo, wiki, "US", limiter) },
		"delta TV ingest complete":    func() error { return runDeltaTVIngestion(ctx, films, wiki, repo, "US", limiter) },
	} {
		var out bytes.Buffer
		before := log.Logger
		log.Logger = zerolog.New(zerolog.SyncWriter(&out))
		err := load()
		log.Logger = before
		if err != nil && !strings.Contains(err.Error(), "influences between directors") { // they come from Wikidata too
			t.Errorf("%s: %v", end, err)
		}
		warnings, told := 0, false
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.Contains(line, `"level":"warn"`) && strings.Contains(line, `"critics":"review scores of Q1: sparql returned status 503`) {
				warnings++
			}
			told = told || strings.Contains(line, end) && strings.Contains(line, `"processed":2,`) && strings.Contains(line, `"without_wikidata":2,`)
		}
		if warnings != 2 || !told {
			t.Errorf("%s: %d warnings, told at the end: %t\n%s", end, warnings, told, &out)
		}
	}
}

func TestALoadWaitsForCritics(t *testing.T) {
	for name, c := range map[string]struct {
		refused    int
		retryAfter string
		asked      int
		lost       time.Duration
		answered   bool
	}{
		"not when nobody says so":   {0, "", 3, 0, true},
		"a second":                  {1, "1", 4, time.Second, true},
		"it does not wait for ever": {99, "0", 5, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, asked := busyWiki(t, c.refused, c.retryAfter)
			wiki := newWikiLoad(wikidata.NewClient())
			found, err := wiki.critics(context.Background(), "Q1")
			lost := time.Duration(wiki.lostOnCritics.Load())
			if (found != nil) != c.answered || (err == nil) != c.answered || *asked != c.asked || lost < c.lost || lost > c.lost+900*time.Millisecond {
				t.Errorf("%+v, %v, asked %d times, lost %s", found, err, *asked, lost)
			}
		})
	}
}

// An outage must not make days of a load, and the end of an outage must not stay unnoticed.
func TestALoadLosesPatience(t *testing.T) {
	for name, c := range map[string]struct {
		critics, plots time.Duration // lost by each of the workers
		runs           time.Duration
		asked          int // three questions for the critics, one for the plot
		unanswered     int64
	}{
		"nothing lost":         {0, 0, 0, 4, 0},
		"a little":             {patience - time.Minute, patience - time.Minute, 0, 4, 0},
		"too much for critics": {patience + time.Minute, 0, 0, 1, 1},
		"too much for plots":   {0, patience + time.Minute, 0, 3, 0},
		"still too much":       {patience + time.Minute, patience + time.Minute, 9 * time.Minute, 0, 1},
		"it tries again":       {patience + time.Minute, patience + time.Minute, 11 * time.Minute, 4, 0},
	} {
		t.Run(name, func(t *testing.T) {
			_, asked := busyWiki(t, 0, "")
			wiki := newWikiLoad(wikidata.NewClient())
			wiki.began = time.Now().Add(-c.runs)
			wiki.lostOnCritics.Store(int64(workers * c.critics))
			wiki.lostOnPlots.Store(int64(workers * c.plots))
			if found, _ := wiki.about(context.Background(), 1, "Q1"); *asked != c.asked || wiki.unanswered.Load() != c.unanswered || (found == nil) != (c.unanswered == 1) {
				t.Errorf("asked %d times, %d titles without an answer, %+v", *asked, wiki.unanswered.Load(), found)
			}
		})
	}

	// Only what gives no answer costs patience, not what is slow
	const slow = 100 * time.Millisecond
	for _, answers := range []bool{true, false} {
		replaceNetwork(t, func(r *http.Request) (*http.Response, error) {
			time.Sleep(slow)
			if !answers {
				return nil, errors.New("no answer")
			}
			return answer(r, http.StatusOK, `{"entities":{},"results":{"bindings":[]}}`)
		})
		wiki := newWikiLoad(wikidata.NewClient())
		wiki.about(context.Background(), 1, "Q1")
		critics, plots := time.Duration(wiki.lostOnCritics.Load()), time.Duration(wiki.lostOnPlots.Load())
		if (critics < slow) != answers || (plots < slow) != answers {
			t.Errorf("answers %t: lost %s and %s", answers, critics, plots)
		}
	}
}
