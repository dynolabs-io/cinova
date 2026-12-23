package graph

import (
	"slices"
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestLoadPosition(t *testing.T) {
	r, ctx := testRepo(t)
	began := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	check := func(load string, since time.Time, want int) {
		t.Helper()
		id, at, err := r.LoadPosition(ctx, load, since)
		must(t, err)
		if id != want || (want != 0 && !at.Equal(began)) {
			t.Errorf("%s: position %d of %s, want %d of %s", load, id, at, want, began)
		}
	}
	check("movie", began, 0)
	must(t, r.SaveLoadPosition(ctx, "movie", began, 500))
	must(t, r.SaveLoadPosition(ctx, "movie", began, 1000))
	check("movie", began.Add(-time.Minute), 1000)
	check("movie", began.Add(time.Minute), 0) // too old
	check("tv", began.Add(-time.Minute), 0)
	must(t, r.SaveLoadPosition(ctx, "tv", began, 7))
	must(t, r.ForgetLoads(ctx, []string{"movie", "other"}))
	check("movie", began.Add(-time.Minute), 0)
	check("tv", began.Add(-time.Minute), 7)
}

func TestTitlesWithoutSynopsis(t *testing.T) {
	r, ctx := testRepo(t)
	for id := int64(101); id <= 103; id++ { // the same popularity
		must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: id, Title: "Film", Overview: "Text", Popularity: 5}))
		must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: id, Name: "Show", Overview: "Text", Popularity: 5}))
	}
	now := time.Now()
	must(t, r.UpdateMovieEnrichmentText(ctx, 101, "Synopsis", ""))
	must(t, r.MarkEnrichmentTried(ctx, "Movie", []int64{101, 103}, now.Add(-time.Hour)))
	must(t, r.MarkEnrichmentTried(ctx, "TVShow", []int64{101}, now))
	for _, c := range []struct {
		name          string
		triedBefore   time.Time
		movies, shows []int64
	}{
		{"never tried", time.Time{}, []int64{102}, []int64{102, 103}},
		{"tried before a minute ago", now.Add(-time.Minute), []int64{103}, []int64{}},
	} {
		movies, err := r.GetMoviesWithoutSynopsis(ctx, c.triedBefore, 5)
		must(t, err)
		shows, err := r.GetTVShowsWithoutSynopsis(ctx, c.triedBefore, 5)
		must(t, err)
		gotMovies, gotShows := []int64{}, []int64{}
		for _, m := range movies {
			gotMovies = append(gotMovies, m.TMDBID)
		}
		for _, s := range shows {
			gotShows = append(gotShows, s.TMDBID)
		}
		if !slices.Equal(gotMovies, c.movies) || !slices.Equal(gotShows, c.shows) {
			t.Errorf("%s: movies %v, shows %v", c.name, gotMovies, gotShows)
		}
	}
	must(t, r.MarkEnrichmentTried(ctx, "Movie", []int64{103}, time.Time{}))
	if movies, err := r.GetMoviesWithoutSynopsis(ctx, time.Time{}, 5); err != nil || len(movies) != 2 {
		t.Errorf("after a forgotten try: %d movies, %v", len(movies), err)
	}
}
