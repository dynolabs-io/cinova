package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/opendata"
	"github.com/dynolabs-io/cinova/backend/internal/scoring"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// An open load takes the most popular titles, leaves those of TMDB alone, and is stopped only when
// the sources are down.
func TestOpenLoad(t *testing.T) {
	first := int(time.Now().UnixNano())
	var ids []int
	var export bytes.Buffer
	gz := gzip.NewWriter(&export)
	for i := range 60 { // the last one is the most popular
		ids = append(ids, first+i)
		fmt.Fprintf(gz, `{"id":%d,"popularity":%d}`+"\n", first+i, i+1)
	}
	gz.Close()
	pg, repo := testCatalogue(t, ids...)
	ctx := context.Background()
	t.Cleanup(func() { _ = repo.ForgetLoads(ctx, []string{"open movie"}) })
	before := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = before })
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(export.Bytes())), Request: r}, nil
	})
	if err := repo.UpsertMovie(ctx, &models.Movie{TMDBID: int64(first + 59), Title: "As TMDB knows it"}); err != nil {
		t.Fatal(err)
	}

	asked := 0
	read := func(_ context.Context, titles []tmdb.Popular) (movies []*opendata.Movie, err error) {
		for _, title := range titles {
			if asked++; title.ID != first+58 { // one that nobody knows
				movies = append(movies, &opendata.Movie{Critics: &wikidata.MovieEnrichment{RTScore: 0.9, MetaScore: -1, IMDbScore: -1},
					Movie: models.Movie{TMDBID: int64(title.ID), Title: "Open", Source: "open", Popularity: title.Popularity, TrailerYouTubeKey: "aaaaaaaaaaa",
						Themes: []models.Theme{{Name: "Loss", Score: 1}}}})
			}
		}
		return movies, nil
	}
	load := func(limit int, read func(context.Context, []tmdb.Popular) ([]*opendata.Movie, error)) error {
		return runOpen(ctx, tmdb.NewClient(""), repo, "movie", limit, true, read, storeOpenMovie)
	}
	if err := load(10, read); err != nil {
		t.Fatal(err)
	}
	var open, reels int
	if err := pg.Pool().QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE vertical_trailer_youtube_key = 'aaaaaaaaaaa') FROM titles
		WHERE source = 'open' AND tmdb_id BETWEEN $1 AND $2`, first+50, first+59).Scan(&open, &reels); err != nil {
		t.Fatal(err)
	}
	if asked != 9 || open != 8 || reels != 8 {
		t.Errorf("asked for %d, stored %d, %d of them for the reels, want 9, 8 and 8", asked, open, reels)
	}
	got, err := repo.GetMovie(ctx, first+57)
	if err != nil {
		t.Fatal(err)
	}
	score := scoring.ComputeFullScore(scoring.ScoreParams{CriticScore: 0.9, AwardScore: 0.5}, scoring.DefaultWeights())
	if got.CinovaScore != score || *got.RTScore != 90 || got.Popularity != 58 || len(got.Themes) != 1 {
		t.Errorf("stored %+v, want the score %g", got, score)
	}

	down := errors.New("down")
	if err := load(60, func(context.Context, []tmdb.Popular) ([]*opendata.Movie, error) { return nil, down }); err == nil {
		t.Error("the sources are down and the load goes on")
	}
	calls := 0
	if err := load(60, func(ctx context.Context, titles []tmdb.Popular) ([]*opendata.Movie, error) {
		if calls++; calls == 2 {
			return nil, down // ten of sixty
		}
		return read(ctx, titles)
	}); err != nil || calls != 2 {
		t.Errorf("one question of %d without an answer: %v", calls, err)
	}
}

// The mark of TVmaze moves the score of a series, although nobody tells how many people gave it.
func TestScoreOfAnOpenShow(t *testing.T) {
	first := int(time.Now().UnixNano())
	_, repo := testCatalogue(t, first, first+1, first+2)
	ctx := context.Background()
	var scores []float64
	for i, mark := range []float64{9.2, 0, 4} { // 0 is no mark
		show := &opendata.Show{Critics: &wikidata.MovieEnrichment{RTScore: -1, MetaScore: -1, IMDbScore: -1},
			TVShow: models.TVShow{TMDBID: int64(first + i), Name: "Open", Source: "open", VoteAverage: mark}}
		if err := storeOpenShow(ctx, repo, show); err != nil {
			t.Fatal(err)
		}
		got, err := repo.GetTVShow(ctx, first+i)
		if err != nil {
			t.Fatal(err)
		}
		if got.VoteCount != 0 {
			t.Errorf("%d votes that nobody counted", got.VoteCount)
		}
		scores = append(scores, got.CinovaScore)
	}
	if !(scores[0] > scores[1] && scores[1] > scores[2]) {
		t.Errorf("scores %v", scores)
	}
}

// With a limit a run ends after that many titles, whether they got a text or not.
func TestLimitOfTexts(t *testing.T) {
	for limit, want := range map[int]int{0: 10, 12: 3, 5: 1} {
		calls := 0
		err := enrichAll(context.Background(), "movie", limit, func(triedBefore time.Time, _ int) (int, int, error) {
			if !triedBefore.IsZero() || calls == 10 {
				return 0, 0, nil
			}
			calls++
			return 5, 5, nil
		})
		if err != nil || calls != want {
			t.Errorf("limit %d: %d calls, want %d; %v", limit, calls, want, err)
		}
	}
}
