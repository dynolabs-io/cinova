package graph

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// emptyNeo4j connects to the database in TEST_NEO4J_URI (user neo4j, password from
// TEST_NEO4J_PASSWORD) and empties it, so it must be disposable. The tests are
// skipped without it.
func emptyNeo4j(t *testing.T) (*MovieRepository, context.Context) {
	t.Helper()
	uri := os.Getenv("TEST_NEO4J_URI")
	if uri == "" {
		t.Skip("TEST_NEO4J_URI is not set")
	}
	ctx := context.Background()
	driver, err := NewDriver(uri, "neo4j", os.Getenv("TEST_NEO4J_PASSWORD"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = driver.Close(ctx) })
	must(t, driver.RunWriteUnit(ctx, `MATCH (n) DETACH DELETE n`, nil))
	must(t, driver.EnsureSchema(ctx))
	return NewMovieRepository(driver), ctx
}

// testRepo fills an empty Neo4j with a few films.
func testRepo(t *testing.T) (*MovieRepository, context.Context) {
	t.Helper()
	r, ctx := emptyNeo4j(t)

	crime, family := models.Genre{ID: 80, Name: "Crime"}, models.Genre{ID: 10751, Name: "Family"}
	imdb := 8.3
	for _, m := range []models.Movie{
		{TMDBID: 949, Title: "Heat", ReleaseDate: "1995-12-15", CinovaScore: 85, Genres: []models.Genre{crime}, IMDbScore: &imdb, Providers: []models.Provider{netflix}},
		{TMDBID: 1, Title: "Ronin", ReleaseDate: "1998-09-25", CinovaScore: 75, Genres: []models.Genre{crime}, Providers: []models.Provider{hulu}},
		{TMDBID: 2, Title: "Thief", ReleaseDate: "1981-03-27", CinovaScore: 78, Genres: []models.Genre{crime}, Providers: []models.Provider{netflix}},
		{TMDBID: 3, Title: "Paddington", ReleaseDate: "2026-12-01", CinovaScore: 88, Genres: []models.Genre{family}, Providers: []models.Provider{netflix}},
		{TMDBID: 4, Title: "Rififi", ReleaseDate: "1955-04-13", CinovaScore: 90, Genres: []models.Genre{crime}}, // nowhere to stream
	} {
		m.PosterPath = "/poster.jpg"
		must(t, r.UpsertMovie(ctx, &m))
		if m.TMDBID != 3 {
			must(t, r.UpsertTheme(ctx, int(m.TMDBID), "heist", 1, "movie"))
		}
	}
	must(t, r.UpsertMood(ctx, 949, "tense", 1, "movie"))
	must(t, r.UpsertMood(ctx, 2, "tense", 1, "movie"))
	must(t, r.UpsertMovieAward(ctx, 3, models.Award{WikidataID: "Q1", AwardName: "Best Film", CeremonyName: "Awards", Year: 2027, RecipientName: "Someone"}))
	must(t, r.UpsertMovieAward(ctx, 949, models.Award{WikidataID: "Q1", AwardName: "Best Film", CeremonyName: "Awards", Year: 1996, IsNomination: true}))
	return r, ctx
}

var (
	netflix = models.Provider{ProviderID: 8, ProviderName: "Netflix", Type: "flatrate", Country: "US"}
	hulu    = models.Provider{ProviderID: 15, ProviderName: "Hulu", Type: "flatrate", Country: "US"}
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func titles(movies []models.Movie) []string {
	out := []string{}
	for _, m := range movies {
		out = append(out, m.Title)
	}
	return out
}

func want(t *testing.T, what string, got, expected interface{}) {
	t.Helper()
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("%s: got %v, want %v", what, got, expected)
	}
}

// newOwner returns a user who liked Heat, saved Thief and dismissed Ronin.
func newOwner(t *testing.T, r *MovieRepository, ctx context.Context) string {
	t.Helper()
	id := uuid.NewString()
	must(t, r.RateTitle(ctx, id, "User", 949, "movie", 1.0))
	must(t, r.SaveTitle(ctx, id, "User", 2, "movie"))
	must(t, r.DismissTitle(ctx, id, "User", 1, "movie"))
	return id
}

func TestMovieScores(t *testing.T) {
	r, ctx := testRepo(t)
	m, err := r.GetMovie(ctx, 949)
	must(t, err)
	if m.IMDbScore == nil || *m.IMDbScore != 8.3 || m.RTScore != nil {
		t.Fatalf("IMDb %v, RT %v", m.IMDbScore, m.RTScore)
	}
}

func TestHomeRows(t *testing.T) {
	r, ctx := testRepo(t)
	ann := newOwner(t, r, ctx)

	fresh, err := r.GetNewReleases(ctx, "US", "2026-10-01", "2026-12-23", 20)
	must(t, err)
	want(t, "new releases", titles(fresh), []string{"Paddington"})
	if len(fresh) == 1 {
		want(t, "genres", fresh[0].Genres, []models.Genre{{ID: 10751, Name: "Family"}})
		want(t, "providers", len(fresh[0].Providers), 1)
	}

	awarded, err := r.GetAwardedMovies(ctx, "US", 20)
	must(t, err)
	if len(awarded) != 1 || awarded[0].Title != "Paddington" || !reflect.DeepEqual(awarded[0].Awards, []string{"Best Film"}) {
		t.Errorf("awarded = %+v", awarded)
	}

	seeds, err := r.GetHomeSeeds(ctx, ann, 5)
	must(t, err)
	sort.Slice(seeds, func(i, j int) bool { return seeds[i].Title < seeds[j].Title })
	want(t, "seeds", seeds, []HomeSeed{{949, "Heat", true}, {2, "Thief", false}})

	// Thief shares more with Heat, but Ronin is newer. Rififi cannot be streamed.
	similar, err := r.GetSimilarMovies(ctx, 949, "nobody", "US", 20)
	must(t, err)
	if len(similar) != 2 || similar[0].Title != "Ronin" || similar[1].Title != "Thief" || !reflect.DeepEqual(similar[0].Shared, []string{"heist"}) {
		t.Errorf("similar = %+v", similar)
	}
	similar, err = r.GetSimilarMovies(ctx, 949, ann, "US", 20)
	must(t, err)
	want(t, "similar without seen films", len(similar), 0)

	for _, tc := range []struct {
		dimension, user string
		names           []string
	}{
		{"provider", "", []string{"Netflix", "Hulu"}}, {"provider", ann, []string{"Netflix"}},
		{"theme", "", []string{"heist"}}, {"theme", ann, []string{"heist"}},
		{"mood", "", []string{"tense"}}, {"mood", ann, []string{"tense"}},
	} {
		names, err := r.GetTopNames(ctx, tc.dimension, tc.user, "US", 5)
		must(t, err)
		want(t, "top "+tc.dimension, names, tc.names)
	}

	dismissed, err := r.GetDismissedIDs(ctx, ann)
	must(t, err)
	want(t, "dismissed", dismissed, map[int64]bool{1: true})
}

func TestDiscoverFilters(t *testing.T) {
	r, ctx := testRepo(t)
	for name, tc := range map[string]struct {
		filter models.DiscoverFilter
		offset int
		want   []string
	}{
		"genre":              {models.DiscoverFilter{Genre: "crime"}, 0, []string{"Ronin", "Heat", "Thief"}},
		"theme and provider": {models.DiscoverFilter{Theme: "Heist", Provider: "netflix"}, 0, []string{"Heat", "Thief"}},
		"mood":               {models.DiscoverFilter{Mood: "tense"}, 0, []string{"Heat", "Thief"}},
		"second page":        {models.DiscoverFilter{Genre: "Crime"}, 2, []string{"Thief"}},
		"no match":           {models.DiscoverFilter{Genre: "Western"}, 0, []string{}},
	} {
		movies, err := r.GetDiscoverMosaic(ctx, "US", tc.filter, 20, tc.offset)
		must(t, err)
		want(t, name, titles(movies), tc.want)
	}
	all, err := r.GetDiscoverMosaic(ctx, "US", models.DiscoverFilter{}, 20, 0)
	must(t, err)
	want(t, "unfiltered", len(all), 4)
}

func TestAwardWinners(t *testing.T) {
	r, ctx := testRepo(t)
	got, err := r.GetAwardWinners(ctx, "Q1")
	must(t, err)
	want(t, "award", got.Award.AwardName, "Best Film")
	if len(got.Winners) != 2 {
		t.Fatalf("winners = %+v", got.Winners)
	}
	first, second := got.Winners[0], got.Winners[1]
	if first.Title != "Paddington" || first.AwardYear != 2027 || first.RecipientName != "Someone" || first.IsNomination ||
		second.Title != "Heat" || !second.IsNomination {
		t.Fatalf("winners = %+v", got.Winners)
	}
	if _, err := r.GetAwardWinners(ctx, "Q2"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown award: %v", err)
	}
}

func TestProvidersOfMovieAndShowWithTheSameID(t *testing.T) {
	r, ctx := testRepo(t)
	must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: 949, Name: "A show", Providers: []models.Provider{hulu}}))
	must(t, r.UpsertProvider(ctx, 949, "movie", []models.Provider{netflix, {ProviderID: 2, ProviderName: "Apple TV", Type: "rent"}}, "US"))

	count := func(label string) int64 {
		records, err := r.driver.RunQuery(ctx, `MATCH (:`+label+` {tmdb_id: 949})-[:AVAILABLE_ON {country: 'US'}]->(p) RETURN count(p) AS n`, nil)
		must(t, err)
		n, _ := records[0].Get("n")
		return int64Val(n)
	}
	want(t, "movie providers", count("Movie"), int64(2))
	want(t, "show providers", count("TVShow"), int64(1))

	for mediaType, expected := range map[string][]string{"movie": {"Apple TV", "Netflix"}, "tv": {"Hulu"}} {
		providers, err := r.GetStreamingProviders(ctx, 949, mediaType, "US")
		must(t, err)
		names := []string{}
		for _, p := range providers {
			names = append(names, p.ProviderName)
		}
		sort.Strings(names)
		want(t, "where to watch the "+mediaType, names, expected)
	}
	elsewhere, err := r.GetStreamingProviders(ctx, 949, "tv", "DE")
	must(t, err)
	want(t, "providers of the show in another country", len(elsewhere), 0)
}

func TestSavingAMovieLeavesTheShowWithTheSameIDAlone(t *testing.T) {
	r, ctx := testRepo(t)
	must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: 949, Name: "A show"}))
	watchlist := func(mediaType string) []string {
		id := uuid.NewString()
		must(t, r.SaveTitle(ctx, id, "User", 949, mediaType))
		must(t, r.RateTitle(ctx, id, "User", 949, mediaType, 1.0))
		must(t, r.DismissTitle(ctx, id, "User", 949, mediaType))
		records, err := r.driver.RunQuery(ctx, `MATCH (:User {id: $id})-[rel]->() RETURN count(rel) AS n`, map[string]interface{}{"id": id})
		must(t, err)
		n, _ := records[0].Get("n")
		want(t, mediaType+": saved, rated and dismissed once each", int64Val(n), int64(3))
		saved, err := r.GetWatchlist(ctx, id, "User")
		must(t, err)
		must(t, r.UnsaveTitle(ctx, id, "User", 949, mediaType))
		left, err := r.GetWatchlist(ctx, id, "User")
		must(t, err)
		want(t, mediaType+": watchlist after removing it", len(left), 0)
		return titles(saved)
	}
	want(t, "movie", watchlist("movie"), []string{"Heat"})
	want(t, "tv", watchlist("tv"), []string{"A show"})
	want(t, "no media type", watchlist(""), []string{"Heat"})
}

func TestMergeKeepsTheLatestRating(t *testing.T) {
	r, ctx := testRepo(t)
	user, first, second := uuid.NewString(), uuid.NewString(), uuid.NewString()
	rate := func(label, id string, tmdbID int, score float64, at string) {
		must(t, r.RateTitle(ctx, id, label, tmdbID, "movie", score))
		must(t, r.driver.RunWriteUnit(ctx, `MATCH (o {id: $id})-[rel:RATED]->(:Movie {tmdb_id: $movie}) SET rel.updated_at = $at`,
			map[string]interface{}{"id": id, "movie": tmdbID, "at": at}))
	}
	rate("User", user, 949, 9, "2026-02-01T00:00:00Z") // newer than both sessions
	rate("Session", first, 949, 4, "2026-01-01T00:00:00Z")
	rate("Session", second, 949, 5, "2026-01-02T00:00:00Z")
	rate("Session", second, 2, 8, "2026-01-02T00:00:00Z") // the latest of two sessions
	rate("Session", first, 2, 3, "2026-01-01T00:00:00Z")
	rate("User", user, 1, 2, "2026-01-01T00:00:00Z") // older than the session
	rate("Session", first, 1, 7, "2026-01-03T00:00:00Z")

	for range 2 { // a repeated merge changes nothing
		must(t, r.MergeSessionsToUser(ctx, []string{first, second}, user))
		records, err := r.driver.RunQuery(ctx, `
			MATCH (:User {id: $id})-[rel:RATED]->(m) RETURN m.tmdb_id AS movie, rel.score AS score, rel.updated_at AS at`,
			map[string]interface{}{"id": user})
		must(t, err)
		got := map[int64]string{}
		for _, rec := range records {
			row := rec.AsMap()
			got[int64Val(row["movie"])] = fmt.Sprint(row["score"], " ", row["at"])
		}
		want(t, "ratings", got, map[int64]string{
			949: "9 2026-02-01T00:00:00Z", 2: "8 2026-01-02T00:00:00Z", 1: "7 2026-01-03T00:00:00Z",
		})
	}
	records, err := r.driver.RunQuery(ctx, `MATCH (s:Session) WHERE s.id IN $ids RETURN s`, map[string]interface{}{"ids": []string{first, second}})
	must(t, err)
	want(t, "sessions left", len(records), 0)
}

func TestSavedMoviesFollowTheAccount(t *testing.T) {
	r, ctx := testRepo(t)
	ann, session := newOwner(t, r, ctx), uuid.NewString()
	must(t, r.SaveTitle(ctx, session, "Session", 3, "movie"))

	saved, err := r.GetSavedMovies(ctx, "Session", []string{session, "nobody"})
	must(t, err)
	if len(saved) != 1 || len(saved[session]) != 1 || saved[session][0].Title != "Paddington" || time.Since(saved[session][0].SavedAt) > time.Minute {
		t.Fatalf("session = %+v", saved)
	}

	must(t, r.MergeSessionsToUser(ctx, []string{session}, ann))
	saved, err = r.GetSavedMovies(ctx, "User", []string{ann})
	must(t, err)
	want(t, "user's watchlist after the merge", len(saved[ann]), 2)
	saved, err = r.GetSavedMovies(ctx, "Session", []string{session})
	must(t, err)
	want(t, "session's watchlist after the merge", len(saved), 0)

	recs, err := r.GetRecommendations(ctx, ann, "User", "US", 20)
	must(t, err)
	want(t, "recommendations without the dismissed film", titles(recs), []string{"Thief"})
}
