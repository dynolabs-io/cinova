package graph

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

type titlePageRepo interface {
	GetMovie(ctx context.Context, tmdbID int) (*models.Movie, error)
	GetTVShow(ctx context.Context, tmdbID int) (*models.TVShow, error)
	GetStreamingProviders(ctx context.Context, tmdbID int, mediaType string, country string) ([]models.Provider, error)
	GetPerson(ctx context.Context, tmdbID int) (*personWithFilmography, error)
	GetAwardWinners(ctx context.Context, wikidataID string) (*models.AwardWinners, error)
}

var _, _ titlePageRepo = (*PostgresRepository)(nil), (*MovieRepository)(nil)

// wantBody compares what the app gets: a missing list is not there, an empty one can be [] or null.
func wantBody(t *testing.T, what string, got, expected any) {
	t.Helper()
	body := func(v any) string {
		data, err := json.MarshalIndent(v, "", " ")
		must(t, err)
		return string(data)
	}
	want(t, what, body(got), body(expected))
}

func isNeo4j(r titlePageRepo) bool {
	_, ok := r.(*MovieRepository)
	return ok
}

// sortLists puts the lists of a title in the order of PostgreSQL. Neo4j returns them in any order.
func sortLists(keywords []models.Keyword, genres []models.Genre, themes []models.Theme, moods []models.Mood, people ...[]models.Person) {
	slices.SortFunc(keywords, func(a, b models.Keyword) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(genres, func(a, b models.Genre) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(themes, func(a, b models.Theme) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Name, b.Name))
	})
	slices.SortFunc(moods, func(a, b models.Mood) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Name, b.Name))
	})
	for _, list := range people {
		slices.SortFunc(list, func(a, b models.Person) int {
			return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.TMDBID, b.TMDBID))
		})
	}
}

func reversed[T any](list []T) []T {
	out := slices.Clone(list)
	slices.Reverse(out)
	return out
}

func TestTitlePages(t *testing.T) {
	// As the pages show them. The databases get every list but the keywords the other way round
	film, show := fullMovie, fullShow
	film.Providers, show.Providers = nil, nil // not part of the two methods
	film.Keywords = []models.Keyword{{ID: 1, Name: "bank \"job\""}, {ID: 5, Name: "los angeles"}}
	film.Themes = []models.Theme{{Name: "Heist", Score: 0.9}, {Name: "Loneliness", Score: 0.9}, {Name: "Duty", Score: 0.7}}
	film.Moods = []models.Mood{{Name: "tense", Score: 0.8}, {Name: "cold", Score: 0.5}, {Name: "melancholic", Score: 0.5}}
	film.Cast = []models.Person{
		{TMDBID: 9999, Name: "First", ProfilePath: "/1.jpg", Role: "McCauley"}, // the billing begins with 0
		{TMDBID: 1158, Name: "Ál Pacino", ProfilePath: "/p.jpg", Role: "Hanna", Order: 1},
		{TMDBID: 10, Name: "Jon Voight", Role: "Nate", Order: 2},
		{TMDBID: 5576, Name: "Val Kilmer", ProfilePath: "/k.jpg", Order: 2},
	}
	film.Directors = []models.Person{ // one of them also acts
		{TMDBID: 638, Name: "Michael Mann", ProfilePath: "/m.jpg", Job: "Director"},
		{TMDBID: 1158, Name: "Ál Pacino", ProfilePath: "/p.jpg", Job: "Director"},
	}
	film.Awards = []models.Award{
		{WikidataID: "Q9", AwardName: "Worst Film", CeremonyName: "Awards", Year: 1997},
		{WikidataID: "Q5", AwardName: "Best Costumes", Year: 1996},
		{WikidataID: "Q1", AwardName: "Best Film", CeremonyName: "Awards", Year: 1996, RecipientName: "Art Linson"},
		{WikidataID: "Q11", AwardName: "Best Film", Year: 1996},
		{WikidataID: "Q3", AwardName: "Best Actor"}, // no year
		{WikidataID: "Q4", AwardName: "Best Score", Year: 1998, IsNomination: true},
		{WikidataID: "Q1", AwardName: "Best Film", CeremonyName: "Awards", Year: 1996, IsNomination: true}, // also won
	}
	show.Keywords = []models.Keyword{{ID: 2, Name: "space"}, {ID: 5, Name: "los angeles"}}
	show.Genres = []models.Genre{{ID: 18, Name: "Drama"}, {ID: 10765, Name: "Sci-Fi & Fantasy"}}
	show.Themes = []models.Theme{{Name: "Heist", Score: 0.9}, {Name: "War", Score: 0.4}}
	show.Moods = []models.Mood{{Name: "epic", Score: 0.7}, {Name: "cold", Score: 0.5}}
	show.Cast = []models.Person{{TMDBID: 1158, Name: "Ál Pacino", ProfilePath: "/p.jpg", Role: "Himself", Order: 2}, {TMDBID: 12, Name: "Shohreh", Order: 3}}
	show.Creators = []models.Person{{TMDBID: 11, Name: "Mark Fergus", ProfilePath: "/f.jpg"}, {TMDBID: 13, Name: "Hawk Ostby"}}

	filmIn, showIn := film, show
	filmIn.Genres, filmIn.Themes, filmIn.Moods = reversed(film.Genres), reversed(film.Themes), reversed(film.Moods)
	filmIn.Cast, filmIn.Directors, filmIn.Awards = reversed(film.Cast), reversed(film.Directors), reversed(film.Awards)
	filmIn.Providers = fullMovie.Providers
	showIn.Genres, showIn.Themes, showIn.Moods = reversed(show.Genres), reversed(show.Themes), reversed(show.Moods)
	showIn.Cast, showIn.Creators = reversed(show.Cast), reversed(show.Creators)
	showIn.Providers = fullShow.Providers

	d := testData{movies: []models.Movie{filmIn, bareMovie}, shows: []models.TVShow{showIn, bareShow}}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r titlePageRepo) {
		m, err := r.GetMovie(ctx, 949)
		must(t, err)
		s, err := r.GetTVShow(ctx, 949)
		must(t, err)
		wantShow := show
		if isNeo4j(r) {
			sortLists(m.Keywords, m.Genres, m.Themes, m.Moods, m.Cast, m.Directors)
			slices.SortFunc(m.Awards, func(a, b models.Award) int {
				nomination := map[bool]int{true: 1}
				return cmp.Or(nomination[a.IsNomination]-nomination[b.IsNomination], b.Year-a.Year,
					cmp.Compare(a.AwardName, b.AwardName), cmp.Compare(a.WikidataID, b.WikidataID))
			})
			sortLists(s.Keywords, s.Genres, s.Themes, s.Moods, s.Cast)
			wantShow.Creators, wantShow.Keywords = nil, nil // it never finds them
		}
		wantBody(t, "film", m, film)
		wantBody(t, "show", s, wantShow)

		m, err = r.GetMovie(ctx, 1)
		must(t, err)
		bare := bareMovie
		bare.VerticalTrailerYouTubeKey = ""
		wantBody(t, "film without lists", m, bare)
		s, err = r.GetTVShow(ctx, 1)
		must(t, err)
		wantBody(t, "show without lists", s, bareShow)
	})
}

func TestTitlePagesThatAreNotThere(t *testing.T) {
	d := testData{movies: []models.Movie{{TMDBID: 2, Title: "Only a film"}}, shows: []models.TVShow{{TMDBID: 3, Name: "Only a show"}}}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r titlePageRepo) {
		calls := func(ctx context.Context) map[string]error {
			_, movie := r.GetMovie(ctx, 3)
			_, show := r.GetTVShow(ctx, 2)
			_, person := r.GetPerson(ctx, 4)
			_, award := r.GetAwardWinners(ctx, "Q5")
			return map[string]error{"movie 3 not found": movie, "tv show 2 not found": show, "person 4 not found": person, "award Q5 not found": award}
		}
		for message, err := range calls(ctx) {
			if err == nil || err.Error() != message {
				t.Errorf("got %v, want %s", err, message)
			}
		}
		// The handlers answer 404 for these words, so a database that does not answer must not cause them
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		for message, err := range calls(cancelled) {
			if err == nil || strings.Contains(err.Error(), "not found") {
				t.Errorf("without a database: got %v instead of %s", err, message)
			}
		}
		if _, err := r.GetStreamingProviders(cancelled, 2, "movie", "US"); err == nil {
			t.Error("providers without a database: no error")
		}
	})
}

func TestProvidersOfATitle(t *testing.T) {
	offer := func(id int64, name string, priority int, country string, kinds ...string) (out []models.Provider) {
		for _, kind := range kinds {
			out = append(out, models.Provider{ProviderID: id, ProviderName: name, LogoPath: "/" + name, DisplayPriority: priority, Type: kind, Country: country})
		}
		return out
	}
	d := testData{
		movies: []models.Movie{
			{TMDBID: 949, Title: "Heat", Providers: slices.Concat(
				offer(3, "Google", 7, "US", "buy"), offer(2, "Apple", 5, "US", "buy", "rent"),
				offer(8, "Netflix", 2, "US", "rent", "buy", "free", "flatrate"), offer(73, "Tubi", 4, "US", "buy", "rent", "free"),
				offer(15, "Hulu", 0, "US", "flatrate"),
				offer(8, "Netflix", 2, "TR", "buy"), offer(9, "BluTV", 1, "TR", "flatrate"))},
			{TMDBID: 1, Title: "Nowhere"},
		},
		shows: []models.TVShow{{TMDBID: 949, Name: "A show", Providers: offer(99, "Peacock", 1, "US", "flatrate")}},
	}
	shown := func(id int64, name, country, kind string) models.Provider {
		return models.Provider{ProviderID: id, ProviderName: name, LogoPath: "/" + name, Type: kind, Country: country}
	}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r titlePageRepo) {
		for _, tc := range []struct {
			mediaType string
			id        int
			country   string
			want      []models.Provider
		}{
			{"movie", 949, "US", []models.Provider{shown(15, "Hulu", "US", "flatrate"), shown(8, "Netflix", "US", "flatrate"),
				shown(73, "Tubi", "US", "free"), shown(2, "Apple", "US", "rent"), shown(3, "Google", "US", "buy")}},
			{"tv", 949, "US", []models.Provider{shown(99, "Peacock", "US", "flatrate")}},
			{"tv", 949, "TR", []models.Provider{}},
			{"movie", 949, "TR", []models.Provider{shown(9, "BluTV", "TR", "flatrate"), shown(8, "Netflix", "TR", "buy")}},
			{"movie", 949, "FR", []models.Provider{}},
			{"movie", 949, "us", []models.Provider{}},
			{"movie", 1, "US", []models.Provider{}},
			{"movie", 404, "US", []models.Provider{}},
		} {
			got, err := r.GetStreamingProviders(ctx, tc.id, tc.mediaType, tc.country)
			must(t, err)
			wantBody(t, "providers of the "+tc.mediaType+" in "+tc.country, got, tc.want)
		}
	})
}

func TestPersonPage(t *testing.T) {
	ann := models.Person{TMDBID: 7, Name: "Ann", ProfilePath: "/ann.jpg"}
	bob := models.Person{TMDBID: 8, Name: "Bob"}
	as := func(p models.Person, role string) models.Person {
		p.Role = role
		return p
	}
	d := testData{
		movies: []models.Movie{
			{TMDBID: 10, Title: "Undated", Cast: []models.Person{ann}},
			{TMDBID: 11, Title: "Old", ReleaseDate: "1995-12-15", PosterPath: "/old.jpg", CinovaScore: 81.5, Cast: []models.Person{as(ann, "Eve"), bob}},
			{TMDBID: 14, Title: "New", ReleaseDate: "2026-02-01", Cast: []models.Person{ann}},
			{TMDBID: 13, Title: "Early in the same year", ReleaseDate: "2026-01-01", Directors: []models.Person{ann}, Cast: []models.Person{as(ann, "Herself")}},
			{TMDBID: 12, Title: "On the same day", ReleaseDate: "2026-02-01", Directors: []models.Person{ann}},
			{TMDBID: 15, Title: "By others", ReleaseDate: "2026-02-01", Cast: []models.Person{bob}},
		},
		shows: []models.TVShow{
			{TMDBID: 11, Name: "A show", FirstAirDate: "2020-01-01", Cast: []models.Person{ann}, Creators: []models.Person{ann, {TMDBID: 9, Name: "Only shows"}}},
		},
	}
	want := personWithFilmography{Person: ann, Filmography: []filmographyEntry{
		{TMDBID: 12, Title: "On the same day", Year: "2026", Role: "DIRECTED"},
		{TMDBID: 14, Title: "New", Year: "2026", Role: "ACTED_IN"},
		{TMDBID: 13, Title: "Early in the same year", Year: "2026", Role: "ACTED_IN"},
		{TMDBID: 13, Title: "Early in the same year", Year: "2026", Role: "DIRECTED"},
		{TMDBID: 11, Title: "Old", PosterPath: "/old.jpg", CinovaScore: 81.5, Year: "1995", Role: "ACTED_IN"},
		{TMDBID: 10, Title: "Undated", Role: "ACTED_IN"},
	}}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r titlePageRepo) {
		got, err := r.GetPerson(ctx, 7)
		must(t, err)
		expected := personWithFilmography{Person: ann, Filmography: slices.Clone(want.Filmography)}
		if isNeo4j(r) { // it has no order and never finds the year
			for i := range expected.Filmography {
				expected.Filmography[i].Year = ""
			}
			for _, films := range [][]filmographyEntry{got.Filmography, expected.Filmography} {
				slices.SortFunc(films, func(a, b filmographyEntry) int {
					return cmp.Or(cmp.Compare(a.TMDBID, b.TMDBID), cmp.Compare(a.Role, b.Role))
				})
			}
		}
		wantBody(t, "person", got, expected)

		got, err = r.GetPerson(ctx, 9)
		must(t, err)
		wantBody(t, "person without films", got, personWithFilmography{
			Person: models.Person{TMDBID: 9, Name: "Only shows"}, Filmography: []filmographyEntry{},
		})
	})
}

func TestAwardPage(t *testing.T) {
	award := models.Award{WikidataID: "Q1", AwardName: "Best Film", CeremonyName: "Awards"}
	film := func(id int64, title string, awards ...models.Award) models.Movie {
		return models.Movie{TMDBID: id, MediaType: "movie", Title: title, Awards: awards}
	}
	won := func(year int, recipient string) models.Award {
		a := award
		a.Year, a.RecipientName = year, recipient
		return a
	}
	nominated := func(year int, recipient string) models.Award {
		a := won(year, recipient)
		a.IsNomination = true
		return a
	}
	full := fullMovie
	full.Awards = []models.Award{won(1996, "Art Linson"), {WikidataID: "Q2", AwardName: "Another", Year: 2020}}
	d := testData{movies: []models.Movie{
		film(21, "No year", nominated(0, "")), film(2, "Ámbar", won(1997, "")), film(3, "Zulu", won(1997, "")),
		film(4, "Nominated", nominated(1997, "Someone")), film(5, "Both", nominated(1999, "Nominee"), won(1990, "Winner")),
		film(6, "Only another award", full.Awards[1]), full, bareMovie,
	}}

	entry := func(id int64, title string, year int, recipient string, isNomination bool) models.AwardWinner {
		return models.AwardWinner{Movie: film(id, title), AwardYear: year, RecipientName: recipient, IsNomination: isNomination}
	}
	heat := fullMovie // without what is in the other tables
	heat.Genres, heat.Keywords, heat.Themes, heat.Moods = nil, nil, nil, nil
	heat.Cast, heat.Directors, heat.Awards, heat.Providers = nil, nil, nil, nil
	winners := []models.AwardWinner{
		entry(4, "Nominated", 1997, "Someone", true), entry(3, "Zulu", 1997, "", false), entry(2, "Ámbar", 1997, "", false),
		{Movie: heat, AwardYear: 1996, RecipientName: "Art Linson"},
		entry(5, "Both", 1990, "Winner", false), entry(21, "No year", 0, "", true),
	}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r titlePageRepo) {
		got, err := r.GetAwardWinners(ctx, "Q1")
		must(t, err)
		wantBody(t, "award", got, models.AwardWinners{Award: award, Winners: winners})

		// An award whose film is gone
		empty := models.Award{WikidataID: "Q7", AwardName: "Best Song"}
		switch r := r.(type) {
		case *PostgresRepository:
			_, err = r.pool.Exec(ctx, `INSERT INTO awards (wikidata_id, award_name) VALUES ('Q7', 'Best Song')`)
		case *MovieRepository:
			err = r.UpsertMovieAward(ctx, 404, empty)
		}
		must(t, err)
		got, err = r.GetAwardWinners(ctx, "Q7")
		must(t, err)
		wantBody(t, "award without films", got, models.AwardWinners{Award: empty, Winners: []models.AwardWinner{}})
	})
}

// What Neo4j cannot answer: it has no order for equal values, and no awards of shows.
func TestTitlePagesInPostgres(t *testing.T) {
	award := models.Award{WikidataID: "Q1", AwardName: "Best Film", Year: 1997}
	sameTitle := func(id int64) models.Movie {
		return models.Movie{TMDBID: id, Title: "Same", Awards: []models.Award{award}, Providers: []models.Provider{
			{ProviderID: 30, ProviderName: "Later", Type: "flatrate", Country: "US"}, {ProviderID: 20, ProviderName: "Sooner", Type: "buy", Country: "US"},
		}}
	}
	r := postgresWith(t, testData{
		movies: []models.Movie{sameTitle(9), sameTitle(5), sameTitle(7)}, shows: []models.TVShow{{TMDBID: 5, Name: "A show"}},
	})
	ctx := context.Background()
	_, err := r.pool.Exec(ctx, `INSERT INTO title_awards (media_type, tmdb_id, award_id, is_nomination) VALUES ('tv', 5, 'Q1', false)`)
	must(t, err)
	// Without statistics PostgreSQL reads an index, which gives the right order also without ORDER BY
	_, err = r.pool.Exec(ctx, `ANALYZE titles, title_awards`)
	must(t, err)

	m, err := r.GetMovie(ctx, 5)
	must(t, err)
	want(t, "awards without those of the show", m.Awards, []models.Award{award})

	page, err := r.GetAwardWinners(ctx, "Q\x001\xff") // PostgreSQL refuses such a text
	must(t, err)
	ids := []int64{}
	for _, w := range page.Winners {
		ids = append(ids, w.TMDBID)
	}
	want(t, "films with the same title", ids, []int64{5, 7, 9})

	providers, err := r.GetStreamingProviders(ctx, 5, "movie", "U\x00S\xff")
	must(t, err)
	names := []string{}
	for _, p := range providers {
		names = append(names, p.ProviderName)
	}
	want(t, "providers with the same priority", names, []string{"Sooner", "Later"})
}
