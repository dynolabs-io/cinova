package graph

import (
	"context"
	"os"
	"reflect"
	"sort"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// TestSearchTitles needs a disposable Neo4j in TEST_NEO4J_URI (user neo4j, password from
// TEST_NEO4J_PASSWORD). It empties the database first.
func TestSearchTitles(t *testing.T) {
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
	r := NewMovieRepository(driver)
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	do(driver.RunWriteUnit(ctx, `MATCH (n) DETACH DELETE n`, nil))

	crime, scifi, both := models.Genre{ID: 80, Name: "Crime"}, models.Genre{ID: 878, Name: "Science Fiction"}, models.Genre{ID: 10765, Name: "Sci-Fi & Fantasy"}
	netflix := models.Provider{ProviderID: 8, ProviderName: "Netflix", Type: "flatrate", Country: "US"}
	pacino, deniro := models.Person{TMDBID: 1158, Name: "Al Pacino"}, models.Person{TMDBID: 380, Name: "Robert De Niro"}
	jeunet := models.Person{TMDBID: 2419, Name: "Jean-Pierre Jeunét"}
	for _, m := range []models.Movie{
		{TMDBID: 1, Title: "Heat", Overview: "A thief plans a last job.", ReleaseDate: "1995-12-15", Runtime: 170, VoteAverage: 7.9, CinovaScore: 85, Genres: []models.Genre{crime}, Cast: []models.Person{pacino, deniro}, Providers: []models.Provider{netflix}},
		{TMDBID: 2, Title: "Ocean's Eleven", Overview: "Eleven friends rob a casino.", ReleaseDate: "2001-12-07", Runtime: 117, VoteAverage: 7.4, CinovaScore: 80, Genres: []models.Genre{crime}},
		{TMDBID: 3, Title: "Alien Resurrection", ReleaseDate: "1997-11-12", Runtime: 109, VoteAverage: 6.1, CinovaScore: 60, Genres: []models.Genre{scifi}, Directors: []models.Person{jeunet}, Providers: []models.Provider{{ProviderID: 350, ProviderName: "Apple TV", Type: "flatrate", Country: "US"}}},
		{TMDBID: 4, Title: "Undated"},
		{TMDBID: 5, Title: "İstanbul Hatırası", Overview: "He trains again and again, a coming-of-age story.", ReleaseDate: "1980-01-01", CinovaScore: 10, Directors: []models.Person{{TMDBID: 7, Name: "Krzysztof Kieślowski"}, {TMDBID: 8, Name: "İbrahim Çelikkol"}}, Providers: []models.Provider{{ProviderID: 337, ProviderName: "Disney Plus", Type: "flatrate", Country: "US"}}},
	} {
		do(r.UpsertMovie(ctx, &m))
	}
	do(r.UpsertTVShow(ctx, &models.TVShow{TMDBID: 1, Name: "The Expanse", FirstAirDate: "2015-12-14", VoteAverage: 8.1, CinovaScore: 83, Genres: []models.Genre{both}}))
	do(driver.RunWriteUnit(ctx, `MATCH (m:Movie {tmdb_id: 4}) REMOVE m.cinova_score`, nil))
	do(r.UpsertTheme(ctx, 1, "Heist", 1, "movie"))
	do(r.UpsertTheme(ctx, 3, "Rogue AI", 1, "movie"))
	do(r.UpsertMood(ctx, 2, "playful", 1, "movie"))

	for name, tc := range map[string]struct {
		filter SearchFilter
		want   []string
	}{
		"part of a title":          {SearchFilter{Title: "HEA"}, []string{"Heat"}},
		"title with apostrophe":    {SearchFilter{Title: "ocean's"}, []string{"Ocean's Eleven"}},
		"title typed on a phone":   {SearchFilter{Title: "Ocean’s"}, []string{"Ocean's Eleven"}},
		"title without a letter":   {SearchFilter{Title: "\u0301"}, nil},
		"person without a letter":  {SearchFilter{People: []string{"Al Pacino", "\u0301"}}, nil},
		"provider without a name":  {SearchFilter{Providers: []string{"+"}}, nil},
		"topic without a letter":   {SearchFilter{Topics: []string{"-"}}, nil},
		"title of a show":          {SearchFilter{Title: "expanse"}, []string{"The Expanse"}},
		"theme or text":            {SearchFilter{Topics: []string{"heist", "casino"}}, []string{"Heat", "Ocean's Eleven"}},
		"mood":                     {SearchFilter{Topics: []string{"Playful"}}, []string{"Ocean's Eleven"}},
		"genre of films and shows": {SearchFilter{Genres: [][]string{{"science fiction", "sci-fi"}}}, []string{"Alien Resurrection", "The Expanse"}},
		"all genres":               {SearchFilter{Genres: [][]string{{"crime"}, {"sci-fi"}}}, nil},
		"shows only":               {SearchFilter{MediaType: "tv"}, []string{"The Expanse"}},
		"all people":               {SearchFilter{People: []string{"Al Pacino", "de niro"}}, []string{"Heat"}},
		"short topic, whole word":  {SearchFilter{Topics: []string{"ai"}}, []string{"Alien Resurrection"}},
		"start of a word":          {SearchFilter{Topics: []string{"rain", "job", "frien"}}, []string{"Heat", "Ocean's Eleven"}},
		"topic with hyphens":       {SearchFilter{Topics: []string{"coming of age"}}, []string{"İstanbul Hatırası"}},
		"topic is no pattern":      {SearchFilter{Topics: []string{".*", "h.ist", "(", "\\E.*"}}, nil},
		"Turkish title":            {SearchFilter{Title: "İSTANBUL HATI"}, []string{"İstanbul Hatırası"}},
		"title without accents":    {SearchFilter{Title: "istanbul hatirasi"}, []string{"İstanbul Hatırası"}},
		"Polish and Turkish name":  {SearchFilter{People: []string{"Krzysztof Kieślowski", "ibrahim celikkol"}}, []string{"İstanbul Hatırası"}},
		"Apple TV+ is Apple TV":    {SearchFilter{Providers: []string{"Apple TV+"}}, []string{"Alien Resurrection"}},
		"provider with a plus":     {SearchFilter{Providers: []string{"Disney+"}}, []string{"İstanbul Hatırası"}},
		"accents in a name":        {SearchFilter{People: []string{"Jéunet"}}, []string{"Alien Resurrection"}},
		"provider":                 {SearchFilter{Providers: []string{"netflix"}}, []string{"Heat"}},
		"years":                    {SearchFilter{MinYear: 1996, MaxYear: 2001}, []string{"Alien Resurrection", "Ocean's Eleven"}},
		"until a year":             {SearchFilter{MaxYear: 1995}, []string{"Heat", "İstanbul Hatırası"}},
		"rating":                   {SearchFilter{MinRating: 7.5}, []string{"Heat", "The Expanse"}},
		"runtime":                  {SearchFilter{MaxRuntime: 110}, []string{"Alien Resurrection"}},
	} {
		got, err := r.SearchTitles(ctx, tc.filter, "US", 20)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var titles []string
		for _, m := range got {
			titles = append(titles, m.Title)
		}
		sort.Strings(titles)
		if !reflect.DeepEqual(titles, tc.want) {
			t.Errorf("%s: got %q, want %q", name, titles, tc.want)
		}
	}

	// Text that would change the query if it were part of it finds nothing and does no harm
	for _, s := range []string{`') OR true OR ('`, `x' OR 1=1 //`, `"}) MATCH (x) DETACH DELETE x //`, "`$title`", `\' OR true //`} {
		for field, f := range map[string]SearchFilter{
			"title": {Title: s}, "topics": {Topics: []string{s}}, "people": {People: []string{s}},
			"providers": {Providers: []string{s}}, "genres": {Genres: [][]string{{s}}}, "media type": {MediaType: s},
		} {
			if got, err := r.SearchTitles(ctx, f, "US", 20); err != nil || len(got) != 0 {
				t.Errorf("%s %q: %d titles, %v", field, s, len(got), err)
			}
		}
	}
	all, err := r.SearchTitles(ctx, SearchFilter{}, "US", 20)
	do(err)
	if len(all) != 6 || all[0].Title != "Heat" || all[5].Title != "Undated" {
		t.Fatalf("all titles, best first: %+v", all)
	}
	if h := all[0]; h.MediaType != "movie" || h.ReleaseYear != "1995" || len(h.Genres) != 1 || len(h.Providers) != 1 {
		t.Errorf("Heat came back as %+v", h)
	}
	if all[1].MediaType != "tv" || all[1].Title != "The Expanse" || all[1].ReleaseYear != "2015" {
		t.Errorf("the show came back as %+v", all[1])
	}
}
