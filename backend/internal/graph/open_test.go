package graph

import (
	"context"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// Nobody told where the titles of the open sources can be seen. They are in every list, in every
// country, and a list of one service has only what is known to be there.
func TestOpenTitlesAreInTheLists(t *testing.T) {
	drama := models.Genre{ID: 18, Name: "Drama"}
	film := func(id int64, title, source string, offers ...models.Provider) models.Movie {
		return models.Movie{TMDBID: id, Title: title, Source: source, ReleaseDate: "2020-05-05", CinovaScore: float64(90 - id), Popularity: float64(id),
			PosterPath: "/poster.jpg", Genres: []models.Genre{drama}, Themes: []models.Theme{{Name: "Loss", Score: 1}}, Providers: offers,
			Awards: []models.Award{{WikidataID: "Q1", AwardName: "Best Film"}}}
	}
	r, ctx := postgresWith(t, testData{}), context.Background()
	for _, m := range []models.Movie{film(1, "Open", "open"), film(2, "On Netflix", "", netflix), film(3, "Nowhere", "")} {
		if len(m.Providers) > 0 {
			m.ProvidersCountry = "US"
		}
		must(t, r.UpsertMovie(ctx, &m))
		must(t, r.UpsertTheme(ctx, int(m.TMDBID), "Loss", 1, "movie"))
		must(t, r.UpsertMovieAward(ctx, m.TMDBID, m.Awards[0]))
	}
	discover := func(filter models.DiscoverFilter) func(string) ([]models.Movie, error) {
		return func(country string) ([]models.Movie, error) { return r.GetDiscoverMosaic(ctx, country, filter, 20, 0) }
	}
	for what, c := range map[string]struct {
		list   func(country string) ([]models.Movie, error)
		us, tr []string
	}{
		"trending": {func(c string) ([]models.Movie, error) { return r.GetTrending(ctx, c, 20) }, []string{"Open", "On Netflix"}, []string{"Open"}},
		"popular":  {func(c string) ([]models.Movie, error) { return r.GetPopular(ctx, c, 20, 0) }, []string{"On Netflix", "Open"}, []string{"Open"}},
		"dramas":   {discover(models.DiscoverFilter{Genre: "Drama"}), []string{"Open", "On Netflix"}, []string{"Open"}},
		"Netflix":  {discover(models.DiscoverFilter{Provider: "Netflix"}), []string{"On Netflix"}, []string{}},
		"awards": {func(c string) ([]models.Movie, error) {
			got, err := r.GetAwardedMovies(ctx, c, 20)
			movies := []models.Movie{}
			for _, m := range got {
				movies = append(movies, m.Movie)
			}
			return movies, err
		}, []string{"Open", "On Netflix"}, []string{"Open"}},
		"similar": {func(c string) ([]models.Movie, error) {
			got, err := r.GetSimilarMovies(ctx, 3, "nobody", c, 20)
			movies := []models.Movie{}
			for _, m := range got {
				movies = append(movies, m.Movie)
			}
			return movies, err
		}, []string{"Open", "On Netflix"}, []string{"Open"}},
	} {
		for country, expected := range map[string][]string{"US": c.us, "TR": c.tr} {
			got, err := c.list(country)
			must(t, err)
			want(t, what+" in "+country, titles(got), expected)
			for _, m := range got {
				want(t, what+": source of "+m.Title, m.Source, map[bool]string{true: "open"}[m.Title == "Open"])
			}
		}
	}
	themes, err := r.GetTopNames(ctx, "theme", "", "TR", 5)
	must(t, err)
	want(t, "themes in Turkey", themes, []string{"Loss"})
}

// TMDB knows more than the open sources: what it tells replaces what they told, and stays.
func TestTMDBReplacesTheOpenSources(t *testing.T) {
	r, ctx := postgresWith(t, testData{}), context.Background()
	open := models.Movie{TMDBID: 949, Title: "Heat", Source: "open", Overview: "Heat is a film.", OverviewURL: "https://en.wikipedia.org/wiki/Heat",
		PosterPath: "https://i.ytimg.com/vi/aaaaaaaaaaa/hq720.jpg#poster", TrailerYouTubeKey: "aaaaaaaaaaa"}
	must(t, r.UpsertMovie(ctx, &open))
	must(t, r.SetVerticalTrailerKey(ctx, 949, "aaaaaaaaaaa"))
	must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: 1396, Name: "Breaking Bad", Source: "open", OverviewURL: "https://www.tvmaze.com/shows/169"}))
	must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: 1399, Name: "Game of Thrones"}))

	must(t, r.UpsertMovie(ctx, &open)) // the next open load
	got, err := r.GetMovie(ctx, 949)
	must(t, err)
	want(t, "source, page and trailer", []string{got.Source, got.OverviewURL, got.VerticalTrailerYouTubeKey}, []string{"open", open.OverviewURL, "aaaaaaaaaaa"})
	show, err := r.GetTVShow(ctx, 1396)
	must(t, err)
	want(t, "source and page of a show", []string{show.Source, show.OverviewURL}, []string{"open", "https://www.tvmaze.com/shows/169"})
	for mediaType, expected := range map[string]map[int]bool{"movie": {}, "tv": {1399: true}} {
		known, err := r.FromTMDB(ctx, mediaType, []int{949, 1396, 1399, 7})
		must(t, err)
		want(t, "from TMDB: "+mediaType, known, expected)
	}

	must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: 949, Title: "Heat", Overview: "A thief meets a policeman.", PosterPath: "/heat.jpg", TrailerYouTubeKey: "bbbbbbbbbbb"}))
	got, err = r.GetMovie(ctx, 949)
	must(t, err)
	want(t, "from TMDB", []string{got.Source, got.OverviewURL, got.VerticalTrailerYouTubeKey, got.Overview}, []string{"", "", "", "A thief meets a policeman."})
}

// The open sources know a service by its name only. They do not take its logo away.
func TestAServiceWithoutALogo(t *testing.T) {
	r, ctx := postgresWith(t, testData{}), context.Background()
	store := func(id int64, name, logo string) string {
		t.Helper()
		must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: id, Name: "x", ProvidersCountry: "US",
			Providers: []models.Provider{{ProviderID: 8, ProviderName: name, LogoPath: logo, Type: "flatrate", Country: "US"}}}))
		return lines(t, r, `SELECT name || ' ' || logo_path FROM providers`)[0]
	}
	want(t, "only a name", store(1, "netflix", ""), "netflix ")
	want(t, "with a logo", store(2, "Netflix", "/n.jpg"), "Netflix /n.jpg")
	want(t, "again only a name", store(3, "netflix", ""), "Netflix /n.jpg")
	want(t, "offers", lines(t, r, `SELECT tmdb_id::text FROM title_providers`), []string{"1", "2", "3"})
}
