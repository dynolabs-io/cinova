package graph

import (
	"testing"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestLoadPosition(t *testing.T) {
	r, ctx := testRepo(t)
	began := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	check := func(mediaType string, since time.Time, want int) {
		t.Helper()
		id, at, err := r.LoadPosition(ctx, mediaType, since)
		must(t, err)
		if id != want || (want != 0 && !at.Equal(began)) {
			t.Errorf("%s: position %d of %s, want %d of %s", mediaType, id, at, want, began)
		}
	}
	check("movie", began, 0)
	must(t, r.SaveLoadPosition(ctx, "movie", began, 500))
	must(t, r.SaveLoadPosition(ctx, "movie", began, 1000))
	check("movie", began.Add(-time.Minute), 1000)
	check("movie", began.Add(time.Minute), 0) // too old
	check("tv", began.Add(-time.Minute), 0)
}

func TestTitlesWithoutSynopsis(t *testing.T) {
	r, ctx := testRepo(t)
	for id := int64(101); id <= 103; id++ { // the same popularity
		must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: id, Title: "Film", Overview: "Text", Popularity: 5}))
		must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: id, Name: "Show", Overview: "Text", Popularity: 5}))
	}
	movies, err := r.GetMoviesWithoutSynopsis(ctx, 1, 5)
	must(t, err)
	shows, err := r.GetTVShowsWithoutSynopsis(ctx, 1, 5)
	must(t, err)
	if len(movies) != 2 || movies[0].TMDBID != 102 || len(shows) != 2 || shows[0].TMDBID != 102 {
		t.Errorf("movies %v, shows %v", movies, shows)
	}
}
