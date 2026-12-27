package graph

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

var (
	crime, drama = models.Genre{ID: 80, Name: "Crime"}, models.Genre{ID: 18, Name: "Drama"}
	western      = models.Genre{ID: 37, Name: "Western"}
	huluToo      = models.Provider{ProviderID: 16, ProviderName: "Hulu", Type: "flatrate", Country: "US"} // another service of that name
)

func themes(names ...string) (out []models.Theme) {
	for _, name := range names {
		out = append(out, models.Theme{Name: name, Score: 1})
	}
	return out
}

func moods(names ...string) (out []models.Mood) {
	for _, name := range names {
		out = append(out, models.Mood{Name: name, Score: 1})
	}
	return out
}

func wins(names ...string) (out []models.Award) {
	for i, name := range names {
		out = append(out, models.Award{WikidataID: fmt.Sprint("Q", i, name), AwardName: name})
	}
	return out
}

// listData has for each condition of each list a title that only this condition keeps out.
func listData() testData {
	heat := fullMovie
	heat.Themes, heat.Awards = themes("Heist", "Loyalty"), wins("Best Film", "Audience Award", "Best Film")
	nominated := []models.Award{{WikidataID: "Q9", AwardName: "Best Sound", IsNomination: true}}
	heat.Awards = append(heat.Awards, nominated...)
	d := testData{
		movies: []models.Movie{
			heat,
			{TMDBID: 1, Title: "Ronin", ReleaseDate: "1998-09-25", CinovaScore: 75, Popularity: 40, Genres: []models.Genre{crime}, Themes: themes("Heist"),
				Providers: []models.Provider{hulu, huluToo}, Awards: nominated, VerticalTrailerYouTubeKey: "NOT_FOUND"},
			{TMDBID: 2, Title: "Out of Sight", ReleaseDate: "1998-06-26", CinovaScore: 75, Popularity: 45, Genres: []models.Genre{crime},
				Themes: themes("Loyalty", "Heist", "Miami"), Moods: moods("tense"), Providers: []models.Provider{inUS}},
			{TMDBID: 3, Title: "Paddington", ReleaseDate: "2026-12-01", CinovaScore: 88, Popularity: 20, Genres: []models.Genre{{ID: 10751, Name: "Family"}},
				Themes: themes("Kindness"), Providers: []models.Provider{inUS}, Awards: wins("Best Film")},
			{TMDBID: 4, Title: "Rififi", ReleaseDate: "1955-04-13", CinovaScore: 90, Popularity: 10, Genres: []models.Genre{crime},
				Themes: themes("Heist", "tense"), Moods: moods("tense"), Awards: wins("Best Film"), VerticalTrailerYouTubeKey: "rififi"}, // nowhere to see
			{TMDBID: 5, Title: "Eşkıya", ReleaseDate: "1996-11-29", CinovaScore: 95, Popularity: 70, Genres: []models.Genre{crime},
				Themes: themes("Heist", "tense"), Moods: moods("tense"), Providers: []models.Provider{inTR}},
			{TMDBID: 6, Title: "Fifty", ReleaseDate: "2020-01-01", CinovaScore: 50, Popularity: 99, Genres: []models.Genre{crime},
				Themes: themes("tense"), Providers: []models.Provider{inUS}},
			{TMDBID: 7, Title: "No poster", ReleaseDate: "1999-03-31", CinovaScore: 79, Popularity: 5, Genres: []models.Genre{drama},
				Providers: []models.Provider{inUS}, Awards: wins("Best Film"), VerticalTrailerYouTubeKey: "no poster"},
			{TMDBID: 8, Title: "Sixty", ReleaseDate: "2010-01-01", CinovaScore: 60, Popularity: 35, Genres: []models.Genre{drama},
				Themes: themes("tense"), Providers: []models.Provider{rentUS}},
			{TMDBID: 9, Title: "Undated", CinovaScore: 70, Popularity: 35, Genres: []models.Genre{drama}, Providers: []models.Provider{hulu}},
			{TMDBID: 10, Title: "Collateral", ReleaseDate: "2004-08-06", CinovaScore: 72, Popularity: 55, Genres: []models.Genre{crime}, Providers: []models.Provider{hulu}},
			{TMDBID: 11, Title: "Drive", ReleaseDate: "2011-09-16", CinovaScore: 80, Popularity: 50, Genres: []models.Genre{drama},
				Themes: themes("Heist"), Providers: []models.Provider{hulu}},
			{TMDBID: 12, Title: "The Searchers", ReleaseDate: "1956-05-26", CinovaScore: 82, Popularity: 15, Genres: []models.Genre{western},
				Moods: moods("tense"), Providers: []models.Provider{hulu}},
			{TMDBID: 13, Title: "Unforgiven", ReleaseDate: "1992-08-07", CinovaScore: 82, Popularity: 25, Genres: []models.Genre{western},
				Moods: moods("epic"), Providers: []models.Provider{inUS}},
		},
		// Each has the number of a film and is better, newer and more popular
		shows: []models.TVShow{
			fullShow,
			{TMDBID: 4, Name: "Rififi, the series", FirstAirDate: "1998-01-01", CinovaScore: 99, Popularity: 100, PosterPath: "/poster.jpg",
				Genres: []models.Genre{crime}, Themes: themes("Heist"), Moods: moods("tense"), Providers: []models.Provider{inUS}},
			{TMDBID: 11, Name: "Drive, the series", FirstAirDate: "2000-01-01", CinovaScore: 99, Popularity: 100, PosterPath: "/poster.jpg",
				Genres: []models.Genre{western, drama}, Themes: themes("tense", "Heist"), Providers: []models.Provider{inUS}},
		},
	}
	for i := range d.movies {
		if m := &d.movies[i]; m.PosterPath == "" && m.Title != "No poster" {
			m.PosterPath = "/poster.jpg"
		}
	}
	act := func(ownerType, owner, kind, mediaType string, id int64, score float64) {
		d.actions = append(d.actions, userAction{ownerType: ownerType, ownerID: owner, kind: kind, mediaType: mediaType, tmdbID: id, score: score})
	}
	act("User", "ann", "SAVED", "movie", 1, 0)
	act("User", "ann", "RATED", "movie", 949, 1)
	act("User", "ann", "SAVED", "movie", 3, 0)
	act("User", "ann", "RATED", "movie", 2, 1)
	act("User", "ann", "SAVED", "movie", 10, 0)
	act("User", "ann", "RATED", "movie", 1, 1) // so Ronin is the latest
	act("User", "ann", "RATED", "movie", 12, -1)
	act("User", "ann", "DISMISSED", "movie", 9, 0)
	act("User", "ann", "RATED", "tv", 11, 1)
	act("User", "ann", "SAVED", "tv", 11, 0)
	act("User", "ann", "DISMISSED", "tv", 11, 0)
	act("User", "bob", "SAVED", "movie", 949, 0)
	act("User", "bob", "RATED", "movie", 12, -1)
	act("Session", "phone", "RATED", "movie", 13, 1)
	return d
}

// inList is what the app gets of a film in a list: without people, themes and so on, and with
// the providers of one country. The order of genres and providers is not compared.
func inList(m models.Movie, country string) string {
	m.Genres = slices.Clone(m.Genres)
	slices.SortFunc(m.Genres, func(a, b models.Genre) int { return cmp.Compare(a.ID, b.ID) })
	providers := []models.Provider{}
	for _, p := range m.Providers {
		if p.Country == country {
			providers = append(providers, models.Provider{ProviderID: p.ProviderID, ProviderName: p.ProviderName, LogoPath: p.LogoPath, Type: p.Type})
		}
	}
	slices.SortFunc(providers, func(a, b models.Provider) int { return cmp.Compare(a.ProviderID, b.ProviderID) })
	m.MediaType, m.Providers = "movie", providers
	m.Keywords, m.Themes, m.Moods, m.Cast, m.Directors, m.Awards = nil, nil, nil, nil, nil, nil
	if m.VerticalTrailerYouTubeKey == "NOT_FOUND" {
		m.VerticalTrailerYouTubeKey = ""
	}
	out, _ := json.Marshal(m)
	return string(out)
}

func TestLists(t *testing.T) {
	d := listData()
	// films compares the titles of a list, and each film with what was stored
	films := func(t *testing.T, what string, got []models.Movie, country string, expected ...string) {
		t.Helper()
		want(t, what, titles(got), append([]string{}, expected...))
		if got == nil {
			t.Errorf("%s: nil, which is null in the answer", what)
		}
		for _, m := range got {
			i := slices.IndexFunc(d.movies, func(stored models.Movie) bool { return stored.TMDBID == m.TMDBID })
			want(t, what+", all of "+m.Title, inList(m, ""), inList(d.movies[i], country))
		}
	}
	const all = 50

	r, ctx := postgresWith(t, d), context.Background()
	t.Run("GetTrending", func(t *testing.T) {
		for _, tc := range []struct {
			country string
			limit   int
			want    []string
		}{
			{"US", all, []string{"Paddington", "Heat", "Unforgiven", "The Searchers", "Drive", "No poster", "Out of Sight", "Ronin", "Collateral", "Undated", "Sixty", "Fifty"}},
			{"US", 3, []string{"Paddington", "Heat", "Unforgiven"}},
			{"TR", all, []string{"Eşkıya", "Heat"}},
			{"FR", all, nil},
		} {
			got, err := r.GetTrending(ctx, tc.country, tc.limit)
			must(t, err)
			films(t, fmt.Sprint(tc.country, tc.limit), got, tc.country, tc.want...)
		}
	})
	t.Run("GetPopular", func(t *testing.T) {
		for _, tc := range []struct {
			limit, offset int
			want          []string
		}{
			{all, 0, []string{"Fifty", "Heat", "Collateral", "Drive", "Out of Sight", "Ronin", "Undated", "Sixty", "Unforgiven", "Paddington", "The Searchers", "No poster"}},
			{2, 3, []string{"Drive", "Out of Sight"}},
			{5, 10, []string{"The Searchers", "No poster"}},
			{5, 15, nil},
		} {
			got, err := r.GetPopular(ctx, "US", tc.limit, tc.offset)
			must(t, err)
			films(t, fmt.Sprint(tc.limit, " from ", tc.offset), got, "US", tc.want...)
		}
	})
	t.Run("GetReels", func(t *testing.T) {
		for _, country := range []string{"US", "TR", "FR"} { // no filter: also a film that is not in the country, or nowhere
			got, err := r.GetReels(ctx, country, all)
			must(t, err)
			slices.SortFunc(got, func(a, b models.Movie) int { return strings.Compare(a.Title, b.Title) })
			films(t, country, got, country, "Heat", "No poster", "Rififi")
		}
		got, err := r.GetReels(ctx, "US", 2)
		must(t, err)
		want(t, "limit", len(got), 2)
	})
	t.Run("GetDiscoverMosaic", func(t *testing.T) {
		got, err := r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{}, all, 0)
		must(t, err)
		slices.SortFunc(got, func(a, b models.Movie) int { return strings.Compare(a.Title, b.Title) })
		films(t, "no filter", got, "US", "Collateral", "Drive", "Heat", "Out of Sight", "Paddington", "Ronin", "Sixty", "The Searchers", "Undated", "Unforgiven")
		got, err = r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{}, 5, 8)
		must(t, err)
		want(t, "last page", len(got), 2)

		for _, tc := range []struct {
			country       string
			filter        models.DiscoverFilter
			limit, offset int
			want          []string
		}{
			{"US", models.DiscoverFilter{Genre: "cRIME"}, all, 0, []string{"Collateral", "Ronin", "Out of Sight", "Heat"}},
			{"US", models.DiscoverFilter{Genre: "Crime"}, 2, 1, []string{"Ronin", "Out of Sight"}},
			{"US", models.DiscoverFilter{Genre: "Western"}, all, 0, []string{"Unforgiven", "The Searchers"}},
			{"US", models.DiscoverFilter{Theme: "heist"}, all, 0, []string{"Drive", "Ronin", "Out of Sight", "Heat"}},
			{"US", models.DiscoverFilter{Theme: "Tense"}, all, 0, []string{"Sixty"}},
			{"US", models.DiscoverFilter{Mood: "Tense"}, all, 0, []string{"Out of Sight", "Heat", "The Searchers"}},
			{"US", models.DiscoverFilter{Provider: "APPLE TV+"}, all, 0, []string{"Sixty", "Heat"}},
			{"US", models.DiscoverFilter{Provider: "BluTV"}, all, 0, nil},
			{"TR", models.DiscoverFilter{Provider: "BluTV"}, all, 0, []string{"Eşkıya", "Heat"}},
			{"US", models.DiscoverFilter{Theme: "heist", Provider: "Netflix"}, all, 0, []string{"Out of Sight", "Heat"}},
			{"US", models.DiscoverFilter{Genre: "crime", Theme: "loyalty", Mood: "tense", Provider: "apple tv+"}, all, 0, []string{"Heat"}},
			{"US", models.DiscoverFilter{Genre: "Crime", Mood: "epic"}, all, 0, nil},
		} {
			got, err := r.GetDiscoverMosaic(ctx, tc.country, tc.filter, tc.limit, tc.offset)
			must(t, err)
			films(t, fmt.Sprintf("%s %+v", tc.country, tc.filter), got, tc.country, tc.want...)
		}
	})
	t.Run("GetRecommendations", func(t *testing.T) {
		for _, tc := range []struct {
			ownerID, country string
			limit            int
			want             []string
		}{
			{"ann", "US", all, []string{"Drive", "No poster", "Collateral"}},
			{"ann", "US", 2, []string{"Drive", "No poster"}},
			{"ann", "TR", all, []string{"Eşkıya"}},
			{"bob", "US", all, nil}, // saved one and disliked one
			{"phone", "US", all, []string{"The Searchers"}},
			{"nobody", "US", all, nil},
		} {
			got, err := r.GetRecommendations(ctx, tc.ownerID, tc.country, tc.limit)
			must(t, err)
			films(t, tc.ownerID+" in "+tc.country, got, tc.country, tc.want...)
		}
	})
	t.Run("GetNewReleases", func(t *testing.T) {
		got, err := r.GetNewReleases(ctx, "US", "1995-12-15", "2004-08-06", all)
		must(t, err)
		films(t, "from the first to the last day", got, "US", "Collateral", "Ronin", "Out of Sight", "Eşkıya", "Heat")
		got, err = r.GetNewReleases(ctx, "TR", "1995-12-16", "2004-08-05", 2)
		must(t, err)
		films(t, "limit", got, "TR", "Ronin", "Out of Sight")
		got, err = r.GetNewReleases(ctx, "US", "2027-01-01", "2027-02-01", all)
		must(t, err)
		films(t, "none", got, "US")
	})
	t.Run("GetAwardedMovies", func(t *testing.T) {
		awarded := func(country string, limit int) (movies []models.Movie, awards []string) {
			got, err := r.GetAwardedMovies(ctx, country, limit)
			must(t, err)
			movies = []models.Movie{}
			for _, m := range got {
				movies, awards = append(movies, m.Movie), append(awards, strings.Join(m.Awards, ", "))
			}
			return movies, awards
		}
		got, awards := awarded("US", all)
		films(t, "US", got, "US", "Paddington", "Heat")
		want(t, "awards", awards, []string{"Best Film", "Audience Award, Best Film"})
		got, _ = awarded("US", 1)
		films(t, "limit", got, "US", "Paddington")
		got, _ = awarded("TR", all)
		films(t, "TR", got, "TR", "Heat")
	})
	t.Run("GetHomeSeeds", func(t *testing.T) {
		got, err := r.GetHomeSeeds(ctx, "ann", all)
		must(t, err)
		seeds := []HomeSeed{{1, "Ronin", true}, {10, "Collateral", false}, {2, "Out of Sight", true}, {3, "Paddington", false}, {949, "Heat", true}}
		want(t, "ann", got, seeds)
		got, err = r.GetHomeSeeds(ctx, "ann", 2)
		must(t, err)
		want(t, "limit", got, seeds[:2])
		got, err = r.GetHomeSeeds(ctx, "nobody", 2)
		must(t, err)
		want(t, "nobody", got, []HomeSeed{})
	})
	t.Run("GetSimilarMovies", func(t *testing.T) {
		similar := func(seed int64, user, country string, limit int) (movies []models.Movie, shared []string) {
			got, err := r.GetSimilarMovies(ctx, seed, user, country, limit)
			must(t, err)
			movies = []models.Movie{}
			for _, m := range got {
				movies, shared = append(movies, m.Movie), append(shared, strings.Join(m.Shared, ", "))
			}
			return movies, shared
		}
		got, shared := similar(949, "nobody", "US", all)
		films(t, "nobody", got, "US", "Fifty", "Drive", "Sixty", "Out of Sight", "Collateral", "Ronin", "Undated", "The Searchers")
		want(t, "shared", shared, []string{"Crime", "Heist", "Drama", "Heist, Loyalty", "Crime", "Heist", "Drama", ""}) // the last one only a mood
		got, _ = similar(949, "ann", "US", all)
		films(t, "without what ann rated, saved or dismissed", got, "US", "Fifty", "Drive", "Sixty")
		got, _ = similar(949, "", "US", 2)
		films(t, "limit", got, "US", "Fifty", "Drive")
		got, _ = similar(949, "nobody", "TR", all)
		films(t, "TR", got, "TR", "Eşkıya")
		got, _ = similar(12345, "nobody", "US", all)
		films(t, "unknown film", got, "US")
	})
	t.Run("GetSimilar shows", func(t *testing.T) { // the film with the number of the show is another title
		got, err := r.GetSimilar(ctx, "tv", 4, "nobody", "US", all)
		must(t, err)
		shows := []string{}
		for _, m := range got {
			shows = append(shows, m.MediaType+" "+m.Title)
		}
		want(t, "like a show", shows, []string{"tv The Expanse", "tv Drive, the series"})
	})
	t.Run("GetTopNames", func(t *testing.T) {
		for _, tc := range []struct {
			dimension, user, country string
			limit                    int
			want                     []string
		}{
			{"provider", "", "US", all, []string{"Hulu", "Netflix"}}, // five films each
			{"provider", "", "US", 1, []string{"Hulu"}},
			{"provider", "ann", "US", all, []string{"Netflix", "Hulu"}},
			{"provider", "ann", "TR", all, []string{"BluTV"}},
			{"theme", "", "US", all, []string{"Heist", "Loyalty", "Kindness", "Miami", "tense"}},
			{"theme", "ann", "FR", all, []string{"Heist", "Loyalty", "Kindness", "Miami"}},
			{"mood", "", "US", all, []string{"tense", "epic"}},
			{"mood", "ann", "US", all, []string{"tense"}},
			{"mood", "nobody", "US", all, []string{}},
		} {
			got, err := r.GetTopNames(ctx, tc.dimension, tc.user, tc.country, tc.limit)
			must(t, err)
			want(t, fmt.Sprint(tc.dimension, " of ", tc.user, " in ", tc.country), got, tc.want)
		}
		if _, err := r.GetTopNames(ctx, "genre", "", "US", all); err == nil {
			t.Error("no error for an unknown dimension")
		}
	})
	t.Run("GetDismissedIDs", func(t *testing.T) {
		for user, expected := range map[string]map[int64]bool{"ann": {9: true}, "nobody": {}} {
			got, err := r.GetDismissedIDs(ctx, user)
			must(t, err)
			want(t, user, got, expected)
		}
	})
}

// A film that is in no subscription, but free or with ads, is one that people can see.
func TestFilmsWithoutASubscription(t *testing.T) {
	film := func(id int64, title string, score float64, offer models.Provider) models.Movie {
		offer.Country = "US"
		return models.Movie{TMDBID: id, Title: title, CinovaScore: score, PosterPath: "/poster.jpg", Providers: []models.Provider{offer}}
	}
	r, ctx := postgresWith(t, testData{movies: []models.Movie{
		film(1, "Charade", 90, models.Provider{ProviderID: 73, ProviderName: "Tubi TV", Type: "ads"}),
		film(2, "Nosferatu", 80, models.Provider{ProviderID: 191, ProviderName: "Kanopy", Type: "free"}),
		film(3, "Heat", 70, netflix),
	}}), context.Background()
	got, err := r.GetTrending(ctx, "US", 9)
	must(t, err)
	want(t, "trending", titles(got), []string{"Charade", "Nosferatu", "Heat"})
	want(t, "with the service", got[0].Providers, []models.Provider{{ProviderID: 73, ProviderName: "Tubi TV", Type: "ads"}})
	got, err = r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{Provider: "Tubi TV"}, 9, 0)
	must(t, err)
	want(t, "Discover by service", titles(got), []string{"Charade"})
	found, err := r.SearchTitles(ctx, SearchFilter{Providers: []string{"kanopy"}}, "US", 9)
	must(t, err)
	want(t, "search by service", namesOf(found), []string{"Nosferatu"})
	names, err := r.GetTopNames(ctx, "provider", "", "US", 9)
	must(t, err)
	want(t, "subscriptions for Home", names, []string{"Netflix"})
}

// Films that are equal in everything a list sorts by.
func TestTiesInLists(t *testing.T) {
	d := testData{}
	for _, id := range []int64{3, 1, 9, 4, 5, 2} {
		m := models.Movie{TMDBID: id, Title: fmt.Sprint(id), ReleaseDate: "2020-05-05", CinovaScore: 80, Popularity: 10, PosterPath: "/poster.jpg",
			Genres: []models.Genre{drama, crime}, Providers: []models.Provider{inUS}}
		if id != 5 { // 5 shares only the genres
			m.Themes, m.Awards = themes("b", "a", "c"), wins("Second", "First")
		}
		d.movies = append(d.movies, m)
		d.actions = append(d.actions, userAction{ownerType: "User", ownerID: "eve", kind: "SAVED", mediaType: "movie", tmdbID: id, at: testsBegan})
	}
	d.actions = append(d.actions, userAction{ownerType: "User", ownerID: "eve", kind: "RATED", mediaType: "movie", tmdbID: 9, score: 1})

	r, ctx := postgresWith(t, d), context.Background()
	pages := func(what string, page func(offset int) ([]models.Movie, error)) {
		got := []string{}
		for _, offset := range []int{0, 2, 4} {
			movies, err := page(offset)
			must(t, err)
			got = append(got, titles(movies)...)
		}
		want(t, what, got, []string{"1", "2", "3", "4", "5", "9"})
	}
	pages("filtered mosaic", func(offset int) ([]models.Movie, error) {
		return r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{Genre: "Crime"}, 2, offset)
	})
	movies, err := r.GetNewReleases(ctx, "US", "2020-05-05", "2020-05-05", 4)
	must(t, err)
	want(t, "new releases", titles(movies), []string{"1", "2", "3", "4"})
	awarded, err := r.GetAwardedMovies(ctx, "US", 4)
	must(t, err)
	similar, err := r.GetSimilarMovies(ctx, 9, "nobody", "US", 5)
	must(t, err)
	got := []string{}
	for _, m := range awarded {
		got = append(got, m.Title)
		want(t, "awards by name", m.Awards, []string{"First", "Second"})
	}
	for i, m := range similar {
		got = append(got, m.Title)
		want(t, "shared by name", m.Shared, [][]string{{"a", "b", "c"}, {"Crime", "Drama"}}[i/4])
	}
	want(t, "awarded and similar", got, []string{"1", "2", "3", "4", "1", "2", "3", "4", "5"})

	// Without statistics PostgreSQL takes a plan that gives the films by number anyway
	_, err = r.pool.Exec(ctx, `ANALYZE`)
	must(t, err)
	pages("popular", func(offset int) ([]models.Movie, error) { return r.GetPopular(ctx, "US", 2, offset) })
	movies, err = r.GetTrending(ctx, "US", 5)
	must(t, err)
	want(t, "trending", titles(movies), []string{"1", "2", "3", "4", "5"})
	movies, err = r.GetRecommendations(ctx, "eve", "US", 4)
	must(t, err)
	want(t, "recommendations", titles(movies), []string{"1", "2", "3", "4"})
	seeds, err := r.GetHomeSeeds(ctx, "eve", 2)
	must(t, err)
	want(t, "seeds", seeds, []HomeSeed{{1, "1", false}, {2, "2", false}})
	similar, err = r.GetSimilarMovies(ctx, 9, "nobody", "US", 5)
	must(t, err)
	got = nil
	for _, m := range similar {
		got = append(got, m.Title)
	}
	want(t, "similar", got, []string{"1", "2", "3", "4", "5"})
}

// When nearly every match falls away, the few that are left are found, however low they rank.
func TestSimilarMoviesWhenFewAreLeft(t *testing.T) {
	d := testData{movies: []models.Movie{{TMDBID: 99, Title: "No genres, no tags", ReleaseDate: "2020-05-05", CinovaScore: 90,
		PosterPath: "/poster.jpg", Providers: []models.Provider{inUS, inTR}}}}
	for id := int64(1); id <= 40; id++ { // 2 and 3 are equal, 4 and 5, and so on
		m := models.Movie{TMDBID: id, Title: fmt.Sprint(id), ReleaseDate: "2020-05-05", CinovaScore: float64(90 - id/2),
			PosterPath: "/poster.jpg", Genres: []models.Genre{crime}, Providers: []models.Provider{inUS}}
		if id == 30 || id == 38 {
			m.Providers = append(m.Providers, inTR)
		}
		d.movies = append(d.movies, m)
		for _, owner := range []string{"all", "most"} {
			if owner == "all" || id < 38 {
				d.actions = append(d.actions, userAction{ownerType: "User", ownerID: owner, kind: "DISMISSED", mediaType: "movie", tmdbID: id})
			}
		}
	}
	r, ctx := postgresWith(t, d), context.Background()
	for _, tc := range []struct {
		what, user, country string
		seed                int64
		want                []string
	}{
		{"all are left", "nobody", "US", 40, []string{"1", "2", "3", "4", "5"}},
		{"two in the country", "nobody", "TR", 40, []string{"30", "38"}},
		{"none in the country", "nobody", "DE", 40, []string{}},
		{"most dismissed", "most", "US", 40, []string{"38", "39"}},
		{"all dismissed", "all", "US", 40, []string{}},
		{"seed without genres and tags", "nobody", "US", 99, []string{}},
	} {
		got, err := r.GetSimilarMovies(ctx, tc.seed, tc.user, tc.country, 5)
		must(t, err)
		if got == nil {
			t.Errorf("%s: nil, which is null in the answer", tc.what)
		}
		names := []string{}
		for _, m := range got {
			names = append(names, m.Title)
		}
		want(t, tc.what, names, tc.want)
	}
}

// Where a film streams is asked for the best films only, not for all that share something: that was
// more than half the cost of the query.
func TestSimilarMoviesAskForFewOffers(t *testing.T) {
	d := testData{}
	for id := int64(1); id <= 2000; id++ {
		d.movies = append(d.movies, models.Movie{TMDBID: id, Title: fmt.Sprint(id), ReleaseDate: "2020-05-05", CinovaScore: float64(id) / 100,
			PosterPath: "/poster.jpg", Genres: []models.Genre{crime}, Providers: []models.Provider{inUS, inTR}})
	}
	r, ctx := postgresWith(t, d), context.Background()
	_, err := r.pool.Exec(ctx, `ANALYZE`)
	must(t, err)

	type node struct {
		Alias string
		Rows  int    `json:"Actual Rows"`
		Loops int    `json:"Actual Loops"`
		Plans []node `json:"Plans"`
	}
	var plan []struct{ Plan node }
	must(t, r.pool.QueryRow(ctx, `EXPLAIN (ANALYZE, FORMAT JSON) `+similarTitles, pgx.QueryExecModeSimpleProtocol, "US", 1, "nobody", 20, "movie").Scan(&plan))
	var offers func(node) int
	offers = func(n node) (read int) {
		if n.Alias == "a" { // of the condition available
			read = n.Rows * n.Loops
		}
		for _, below := range n.Plans {
			read += offers(below)
		}
		return read
	}
	if read := offers(plan[0].Plan); read < 20 || read > 100 {
		t.Errorf("%d offers were read for a list of 20 films", read)
	}
}

// The chance changes the order of similar ranks, but a film far below stays there.
func TestRandomOrderOfLists(t *testing.T) {
	reel := func(id int64, title, released string) models.Movie {
		return models.Movie{TMDBID: id, Title: title, ReleaseDate: released, CinovaScore: 90, PosterPath: "/poster.jpg",
			Genres: []models.Genre{crime}, Providers: []models.Provider{inUS}, VerticalTrailerYouTubeKey: "key"}
	}
	films := []models.Movie{reel(1, "New", "2020-01-01"), reel(2, "Also new", "2020-02-02"), reel(3, "Old", "1980-01-01")}
	r, ctx := postgresWith(t, testData{movies: films}), context.Background()
	seen := map[string]int{}
	for range 40 {
		reels, err := r.GetReels(ctx, "US", 3)
		must(t, err)
		seen["reels: "+strings.Join(titles(reels), ", ")]++
		mosaic, err := r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{}, 3, 0)
		must(t, err)
		seen["mosaic: "+strings.Join(titles(mosaic), ", ")]++
		filtered, err := r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{Genre: "crime"}, 3, 0)
		must(t, err)
		seen["filtered: "+strings.Join(titles(filtered), ", ")]++
	}
	orders := []string{}
	for order := range seen {
		orders = append(orders, order)
	}
	slices.Sort(orders)
	want(t, "orders", orders, []string{"filtered: New, Also new, Old",
		"mosaic: Also new, New, Old", "mosaic: New, Also new, Old", "reels: Also new, New, Old", "reels: New, Also new, Old"})

	// A show is no reel, also when it has such a trailer
	r = postgresWith(t, testData{movies: append(films, reel(4, "Undated counts as 2000", "")), shows: []models.TVShow{fullShow}})
	_, err := r.pool.Exec(ctx, `UPDATE titles SET vertical_trailer_youtube_key = 'key' WHERE media_type = 'tv'`)
	must(t, err)
	got, err := r.GetReels(ctx, "US", 5)
	must(t, err)
	want(t, "with an undated film and a show", titles(got)[2:], []string{"Undated counts as 2000", "Old"})
}

func TestTextsThatPostgresRefusesInLists(t *testing.T) {
	r, ctx := postgresWith(t, listData()), context.Background()
	for _, tc := range []struct {
		country, genre string
		want           int
	}{{"U\x00S\xff", "Cr\x00ime\xff", 4}, {"\xff", "Crime", 0}, {"US", "\x00", 0}} {
		got, err := r.GetDiscoverMosaic(ctx, tc.country, models.DiscoverFilter{Genre: tc.genre}, 20, 0)
		must(t, err)
		want(t, fmt.Sprintf("%q in %q", tc.genre, tc.country), len(got), tc.want)
	}
	for name, call := range map[string]func(country string) (int, error){
		"GetTrending": func(c string) (int, error) { got, err := r.GetTrending(ctx, c, 20); return len(got), err },
		"GetPopular":  func(c string) (int, error) { got, err := r.GetPopular(ctx, c, 20, 0); return len(got), err },
		"GetReels":    func(c string) (int, error) { got, err := r.GetReels(ctx, c, 20); return len(got), err },
		"GetRecommendations": func(c string) (int, error) {
			got, err := r.GetRecommendations(ctx, "ann", c, 20)
			return len(got), err
		},
		"GetNewReleases": func(c string) (int, error) {
			got, err := r.GetNewReleases(ctx, c, "2026-01-01", "2026-12-31", 20)
			return len(got), err
		},
		"GetAwardedMovies": func(c string) (int, error) { got, err := r.GetAwardedMovies(ctx, c, 20); return len(got), err },
		"GetSimilarMovies": func(c string) (int, error) { got, err := r.GetSimilarMovies(ctx, 949, "", c, 20); return len(got), err },
		"GetTopNames": func(c string) (int, error) {
			got, err := r.GetTopNames(ctx, "provider", "", c, 20)
			return len(got), err
		},
	} {
		if n, err := call("US\x00\xff"); err != nil || n == 0 {
			t.Errorf("%s: %d, %v", name, n, err)
		}
	}
}

func TestErrorsOfLists(t *testing.T) {
	r := postgresWith(t, testData{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, call := range map[string]func() error{
		"GetTrending":        func() error { _, err := r.GetTrending(ctx, "US", 1); return err },
		"GetPopular":         func() error { _, err := r.GetPopular(ctx, "US", 1, 0); return err },
		"GetReels":           func() error { _, err := r.GetReels(ctx, "US", 1); return err },
		"GetDiscoverMosaic":  func() error { _, err := r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{}, 1, 0); return err },
		"GetRecommendations": func() error { _, err := r.GetRecommendations(ctx, "ann", "US", 1); return err },
		"GetNewReleases":     func() error { _, err := r.GetNewReleases(ctx, "US", "", "", 1); return err },
		"GetAwardedMovies":   func() error { _, err := r.GetAwardedMovies(ctx, "US", 1); return err },
		"GetHomeSeeds":       func() error { _, err := r.GetHomeSeeds(ctx, "ann", 1); return err },
		"GetSimilar":         func() error { _, err := r.GetSimilar(ctx, "movie", 1, "ann", "US", 1); return err },
		"GetTopNames":        func() error { _, err := r.GetTopNames(ctx, "mood", "", "US", 1); return err },
		"GetDismissedIDs":    func() error { _, err := r.GetDismissedIDs(ctx, "ann"); return err },
	} {
		if err := call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
