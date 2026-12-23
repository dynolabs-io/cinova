package graph

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

type searchRepo interface {
	SearchTitles(ctx context.Context, f SearchFilter, country string, limit int) ([]models.SearchResult, error)
	GetChatCandidates(ctx context.Context, f ChatFilters, country string) ([]models.MovieSummary, error)
	GetUserChatContext(ctx context.Context, ownerID, ownerType string) (*UserChatContext, error)
}

var _, _ searchRepo = (*PostgresRepository)(nil), (*MovieRepository)(nil)

func genre(id int64, name string) models.Genre { return models.Genre{ID: id, Name: name} }
func person(id int64, name string) models.Person {
	return models.Person{TMDBID: id, Name: name}
}
func streaming(id int64, name, country string) models.Provider {
	return models.Provider{ProviderID: id, ProviderName: name, Type: "flatrate", Country: country}
}

// The show has the number of the first film. Each title stands at the place of its score.
var toSearch = testData{
	movies: []models.Movie{
		{
			TMDBID: 1, Title: "Heat", Overview: "A thief plans a last job.", ReleaseDate: "1995-12-15", Runtime: 170, VoteAverage: 7.9,
			CinovaScore: 85, OriginalLanguage: "en", Genres: []models.Genre{genre(80, "Crime")},
			Themes: []models.Theme{{Name: "Heist", Score: 1}}, Moods: []models.Mood{{Name: "Tense", Score: 1}},
			Cast: []models.Person{person(1158, "Al Pacino"), person(380, "Robert De Niro")}, Directors: []models.Person{person(638, "Michael Mann")},
			Providers: []models.Provider{streaming(8, "Netflix", "US"), streaming(350, "Apple TV", "TR")},
		},
		{
			TMDBID: 2, Title: "Ocean's Eleven", Overview: "Eleven friends rob a casino.", ReleaseDate: "2001-12-07", Runtime: 117, VoteAverage: 7.4,
			CinovaScore: 80, OriginalLanguage: "en", Genres: []models.Genre{genre(80, "Crime")},
			Themes: []models.Theme{{Name: "Revenge", Score: 1}}, Moods: []models.Mood{{Name: "playful", Score: 1}},
		},
		{
			TMDBID: 3, Title: "Alien Resurrection", ReleaseDate: "1997-11-12", Runtime: 109, VoteAverage: 6.1,
			CinovaScore: 60, OriginalLanguage: "en", Genres: []models.Genre{genre(878, "Science Fiction")},
			Themes: []models.Theme{{Name: "Rogue AI", Score: 1}}, Moods: []models.Mood{{Name: "Tense", Score: 1}},
			Directors: []models.Person{person(2419, "Jean-Pierre Jeunét")},
			Providers: []models.Provider{streaming(350, "Apple TV", "US")},
		},
		{
			TMDBID: 5, Title: "İstanbul Hatırası", Overview: "He trains again and again, a coming-of-age story.", ReleaseDate: "1980-01-01",
			CinovaScore: 10, OriginalLanguage: "TR",
			// Robert De Niro only directs here
			Directors: []models.Person{person(7, "Krzysztof Kieślowski"), person(8, "İbrahim Çelikkol"), person(380, "Robert De Niro")},
			Providers: []models.Provider{streaming(337, "Disney Plus", "US")},
		},
		{TMDBID: 4, Title: "Undated"},
	},
	shows: []models.TVShow{{
		TMDBID: 1, Name: "The Expanse", FirstAirDate: "2015-12-14", VoteAverage: 8.1, CinovaScore: 83, OriginalLanguage: "en",
		Genres: []models.Genre{genre(10765, "Sci-Fi & Fantasy")}, Themes: []models.Theme{{Name: "Colonies", Score: 1}},
		Cast: []models.Person{person(12, "Shohreh Aghdashloo")}, Creators: []models.Person{person(11, "Mark Fergus")},
		Providers: []models.Provider{streaming(9, "Prime Video", "US")},
	}},
}

func namesOf(results []models.SearchResult) []string {
	out := []string{}
	for _, m := range results {
		out = append(out, m.Title)
	}
	return out
}

func filmsOf(candidates []models.MovieSummary) []string {
	out := []string{}
	for _, m := range candidates {
		out = append(out, m.Title)
	}
	return out
}

const (
	heat, oceans, alien = "Heat", "Ocean's Eleven", "Alien Resurrection"
	expanse, istanbul   = "The Expanse", "İstanbul Hatırası"
	undated             = "Undated"
)

func TestSearch(t *testing.T) {
	forBoth(t, toSearch, func(t *testing.T, ctx context.Context, r searchRepo) {
		for name, tc := range map[string]struct {
			filter SearchFilter
			want   []string
		}{
			"nothing asked":            {SearchFilter{}, []string{heat, expanse, oceans, alien, istanbul, undated}},
			"empty lists":              {SearchFilter{Genres: [][]string{}, Topics: []string{}, People: []string{}, Providers: []string{}}, []string{heat, expanse, oceans, alien, istanbul, undated}},
			"part of a title":          {SearchFilter{Title: "HEA"}, []string{heat}},
			"title with apostrophe":    {SearchFilter{Title: "ocean's"}, []string{oceans}},
			"title typed on a phone":   {SearchFilter{Title: "Ocean’s"}, []string{oceans}},
			"title without a letter":   {SearchFilter{Title: "\u0301"}, []string{}},
			"title of a show":          {SearchFilter{Title: "expanse"}, []string{expanse}},
			"Turkish title":            {SearchFilter{Title: "İSTANBUL HATI"}, []string{istanbul}},
			"title without accents":    {SearchFilter{Title: "istanbul hatirasi"}, []string{istanbul}},
			"films only":               {SearchFilter{MediaType: "movie"}, []string{heat, oceans, alien, istanbul, undated}},
			"shows only":               {SearchFilter{MediaType: "tv"}, []string{expanse}},
			"theme or text":            {SearchFilter{Topics: []string{"heist", "casino"}}, []string{heat, oceans}},
			"topic in a title":         {SearchFilter{Topics: []string{"alien"}}, []string{alien}},
			"theme of a show":          {SearchFilter{Topics: []string{"colon"}}, []string{expanse}},
			"mood":                     {SearchFilter{Topics: []string{"Playful"}}, []string{oceans}},
			"topic without a letter":   {SearchFilter{Topics: []string{"-"}}, []string{}},
			"one topic with a letter":  {SearchFilter{Topics: []string{"-", "heist"}}, []string{heat}},
			"short topic, whole word":  {SearchFilter{Topics: []string{"ai"}}, []string{alien}},
			"start of a word":          {SearchFilter{Topics: []string{"rain", "job", "frien"}}, []string{heat, oceans}},
			"topic with hyphens":       {SearchFilter{Topics: []string{"coming of age"}}, []string{istanbul}},
			"topic is no pattern":      {SearchFilter{Topics: []string{".*", "h.ist", "(", "\\E.*", "%", "_"}}, []string{}},
			"genre of films and shows": {SearchFilter{Genres: [][]string{{"science fiction", "sci-fi"}}}, []string{expanse, alien}},
			"genre in capitals":        {SearchFilter{Genres: [][]string{{"CRIME"}}}, []string{heat, oceans}},
			"all genres":               {SearchFilter{Genres: [][]string{{"crime"}, {"sci-fi"}}}, []string{}},
			"any genre":                {SearchFilter{Genres: [][]string{{""}}}, []string{heat, expanse, oceans, alien}},
			"genre without a name":     {SearchFilter{Genres: [][]string{{}}}, []string{}},
			"all people":               {SearchFilter{People: []string{"Al Pacino", "de niro"}}, []string{heat}},
			"people of two titles":     {SearchFilter{People: []string{"Al Pacino", "Jeunet"}}, []string{}},
			"cast and director":        {SearchFilter{People: []string{"Al Pacino", "Michael Mann"}}, []string{heat}},
			"actor who also directs":   {SearchFilter{People: []string{"De Niro"}}, []string{heat, istanbul}},
			"creator of a show":        {SearchFilter{People: []string{"fergus"}}, []string{expanse}},
			"accents in a name":        {SearchFilter{People: []string{"Jéunet"}}, []string{alien}},
			"Polish and Turkish name":  {SearchFilter{People: []string{"Krzysztof Kieślowski", "ibrahim celikkol"}}, []string{istanbul}},
			"person without a letter":  {SearchFilter{People: []string{"Al Pacino", "\u0301"}}, []string{}},
			"provider":                 {SearchFilter{Providers: []string{"netflix"}}, []string{heat}},
			"Apple TV+ is Apple TV":    {SearchFilter{Providers: []string{"Apple TV+"}}, []string{alien}},
			"provider with a plus":     {SearchFilter{Providers: []string{"Disney+"}}, []string{istanbul}},
			"any of the providers":     {SearchFilter{Providers: []string{"+", "netflix", "prime"}}, []string{heat, expanse}},
			"provider without a name":  {SearchFilter{Providers: []string{"+"}}, []string{}},
			"years":                    {SearchFilter{MinYear: 1996, MaxYear: 2001}, []string{oceans, alien}},
			"the year itself":          {SearchFilter{MinYear: 1995, MaxYear: 1995}, []string{heat}},
			"from a year":              {SearchFilter{MinYear: 2001}, []string{expanse, oceans}},
			"until a year":             {SearchFilter{MaxYear: 1995}, []string{heat, istanbul}},
			"rating":                   {SearchFilter{MinRating: 7.5}, []string{heat, expanse}},
			"exactly that rating":      {SearchFilter{MinRating: 7.9}, []string{heat, expanse}},
			"runtime":                  {SearchFilter{MaxRuntime: 117}, []string{oceans, alien}},
			"very long":                {SearchFilter{MaxRuntime: 1 << 40}, []string{heat, oceans, alien}},
			"everything together": {SearchFilter{
				MediaType: "movie", Title: "heat", Genres: [][]string{{"crime"}}, Topics: []string{"thief"}, People: []string{"Pacino"},
				Providers: []string{"netflix"}, MinYear: 1990, MaxYear: 1999, MinRating: 7, MaxRuntime: 180,
			}, []string{heat}},
		} {
			got, err := r.SearchTitles(ctx, tc.filter, "US", 20)
			must(t, err)
			want(t, name, namesOf(got), tc.want)
		}

		got, err := r.SearchTitles(ctx, SearchFilter{Providers: []string{"Apple TV"}}, "TR", 20)
		must(t, err)
		want(t, "provider in another country", namesOf(got), []string{heat})
		got, err = r.SearchTitles(ctx, SearchFilter{}, "US", 2)
		must(t, err)
		want(t, "the best two", namesOf(got), []string{heat, expanse})
	})
}

func TestFirstAndLastDayOfAYear(t *testing.T) {
	d := testData{movies: []models.Movie{
		{TMDBID: 1, Title: "the day before", ReleaseDate: "1979-12-31", CinovaScore: 40}, {TMDBID: 2, Title: "first day", ReleaseDate: "1980-01-01", CinovaScore: 30},
		{TMDBID: 3, Title: "last day", ReleaseDate: "1980-12-31", CinovaScore: 20}, {TMDBID: 4, Title: "the day after", ReleaseDate: "1981-01-01", CinovaScore: 10},
	}}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r searchRepo) {
		found, err := r.SearchTitles(ctx, SearchFilter{MinYear: 1980, MaxYear: 1980}, "US", 20)
		must(t, err)
		want(t, "search", namesOf(found), []string{"first day", "last day"})
		candidates, err := r.GetChatCandidates(ctx, ChatFilters{MinYear: 1980, MaxYear: 1980}, "US")
		must(t, err)
		films := filmsOf(candidates)
		slices.Sort(films) // Neo4j returns them in any order
		want(t, "chat", films, []string{"first day", "last day"})
	})
}

func TestSearchOrder(t *testing.T) {
	d := testData{movies: []models.Movie{
		{TMDBID: 9, Title: "third", CinovaScore: 50, Popularity: 7}, {TMDBID: 8, Title: "second", CinovaScore: 50, Popularity: 7},
		{TMDBID: 1, Title: "fourth", CinovaScore: 50, Popularity: 3}, {TMDBID: 10, Title: "first", CinovaScore: 60},
	}}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r searchRepo) {
		got, err := r.SearchTitles(ctx, SearchFilter{}, "US", 20)
		must(t, err)
		want(t, "titles", namesOf(got), []string{"first", "second", "third", "fourth"})
	})
	// Neo4j has no rule for a film and a show with the same number
	d.shows = []models.TVShow{{TMDBID: 8, Name: "second as a show", CinovaScore: 50, Popularity: 7}}
	r := postgresWith(t, d)
	got, err := r.SearchTitles(context.Background(), SearchFilter{}, "US", 3)
	must(t, err)
	want(t, "films first", namesOf(got), []string{"first", "second", "second as a show"})
	candidates, err := r.GetChatCandidates(context.Background(), ChatFilters{}, "US")
	must(t, err)
	want(t, "films for the chat", filmsOf(candidates), []string{"first", "second", "third", "fourth"})
}

// Every field that the app and the chat get
func TestFieldsOfResults(t *testing.T) {
	d := testData{movies: []models.Movie{fullMovie, {TMDBID: 2, Title: "Half a date", ReleaseDate: "199"}}, shows: []models.TVShow{fullShow}}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r searchRepo) {
		inOrder := func(genres []models.Genre, providers []models.Provider) {
			slices.SortFunc(genres, func(a, b models.Genre) int { return cmp.Compare(a.Name, b.Name) })
			slices.SortFunc(providers, func(a, b models.Provider) int { return cmp.Compare(b.ProviderID, a.ProviderID) })
		}
		netflix := models.Provider{ProviderID: 8, ProviderName: "Netflix", LogoPath: "/n.jpg", Type: "flatrate"}
		apple := models.Provider{ProviderID: 2, ProviderName: "Apple TV+", LogoPath: "/a.jpg", Type: "rent"}
		crime, drama := genre(80, "Crime"), genre(18, "Drama")

		found, err := r.SearchTitles(ctx, SearchFilter{MinRating: 1}, "US", 20)
		must(t, err)
		for _, m := range found {
			inOrder(m.Genres, m.Providers)
		}
		want(t, "search", found, []models.SearchResult{
			{
				TMDBID: 949, MediaType: "movie", Title: "Heat", PosterPath: "/poster.jpg", ReleaseYear: "1995", VoteAverage: 7.9, CinovaScore: 85.25,
				Overview: "A thief plans a last job.", Genres: []models.Genre{crime, drama}, Providers: []models.Provider{netflix, apple},
			},
			{
				TMDBID: 949, MediaType: "tv", Title: "The Expanse", PosterPath: "/show.jpg", ReleaseYear: "2015", VoteAverage: 8.1, CinovaScore: 83.5,
				Overview: "A detective.", Genres: []models.Genre{drama}, Providers: []models.Provider{netflix},
			},
		})

		candidates, err := r.GetChatCandidates(ctx, ChatFilters{MinScore: 1}, "US")
		must(t, err)
		for _, m := range candidates {
			inOrder(m.Genres, m.Providers)
		}
		want(t, "chat", candidates, []models.MovieSummary{{
			TMDBID: 949, MediaType: "movie", Title: "Heat", PosterPath: "/poster.jpg", ReleaseYear: "1995", CinovaScore: 85.25,
			Overview: "A thief plans a last job.", CinovaSynopsis: "synopsis", Genres: []models.Genre{crime, drama}, Providers: []models.Provider{netflix, apple},
		}})

		found, err = r.SearchTitles(ctx, SearchFilter{Title: "half"}, "US", 20)
		must(t, err)
		want(t, "year of half a date", found[0].ReleaseYear, "")
		found, err = r.SearchTitles(ctx, SearchFilter{Title: "none"}, "US", 20)
		must(t, err)
		want(t, "a list, not null", found, []models.SearchResult{})
		candidates, err = r.GetChatCandidates(ctx, ChatFilters{Genres: []string{"none"}}, "US")
		must(t, err)
		want(t, "a list, not null", candidates, []models.MovieSummary{})
	})
}

func TestChatCandidates(t *testing.T) {
	forBoth(t, toSearch, func(t *testing.T, ctx context.Context, r searchRepo) {
		for name, tc := range map[string]struct {
			filter ChatFilters
			want   []string
		}{
			"nothing asked, films only":  {ChatFilters{}, []string{heat, oceans, alien, istanbul, undated}},
			"empty lists":                {ChatFilters{Genres: []string{}, Themes: []string{}, Moods: []string{}, Providers: []string{}, Directors: []string{}, Actors: []string{}, ExcludeIDs: []int64{}}, []string{heat, oceans, alien, istanbul, undated}},
			"score":                      {ChatFilters{MinScore: 80}, []string{heat, oceans}},
			"without some":               {ChatFilters{ExcludeIDs: []int64{1, 4}}, []string{oceans, alien, istanbul}},
			"any of the genres":          {ChatFilters{Genres: []string{"Crime", "Science Fiction"}}, []string{heat, oceans, alien}},
			"genre in its own letters":   {ChatFilters{Genres: []string{"crime", "Crim"}}, []string{}},
			"any of the themes":          {ChatFilters{Themes: []string{"HEIS", "rogue"}}, []string{heat, alien}},
			"theme inside a word":        {ChatFilters{Themes: []string{"eist"}}, []string{heat}},
			"a mood is no theme":         {ChatFilters{Themes: []string{"tense"}}, []string{}},
			"a theme is no mood":         {ChatFilters{Moods: []string{"heist"}}, []string{}},
			"any of the moods":           {ChatFilters{Moods: []string{"Playful", "tens"}}, []string{heat, oceans, alien}},
			"theme and mood":             {ChatFilters{Themes: []string{"heist", "revenge"}, Moods: []string{"tense"}}, []string{heat}},
			"films with a theme":         {ChatFilters{Themes: []string{""}}, []string{heat, oceans, alien}},
			"any of the providers":       {ChatFilters{Providers: []string{"Disney+", "Apple TV+"}}, []string{alien, istanbul}},
			"provider without a name":    {ChatFilters{Providers: []string{"+"}}, []string{}},
			"any of the directors":       {ChatFilters{Directors: []string{"mann", "JEUNET", "nobody"}}, []string{heat, alien}},
			"director, not actor":        {ChatFilters{Directors: []string{"De Niro"}}, []string{istanbul}},
			"any of the actors":          {ChatFilters{Actors: []string{"Pácino", "nobody"}}, []string{heat}},
			"actor, not director":        {ChatFilters{Actors: []string{"de niro", "mann"}}, []string{heat}},
			"actor of a show":            {ChatFilters{Actors: []string{"Aghdashloo"}}, []string{}},
			"actor and director":         {ChatFilters{Actors: []string{"Pacino"}, Directors: []string{"Jeunet"}}, []string{}},
			"director without a letter":  {ChatFilters{Directors: []string{"\u0301"}}, []string{}},
			"one of them has no letters": {ChatFilters{Actors: []string{"\u0301", "pacino"}}, []string{heat}},
			"language":                   {ChatFilters{Language: "Tr"}, []string{istanbul}},
			"runtime":                    {ChatFilters{MaxRuntime: 117}, []string{oceans, alien}},
			"very long":                  {ChatFilters{MaxRuntime: 1 << 40}, []string{heat, oceans, alien}},
			"from a year":                {ChatFilters{MinYear: 1997}, []string{oceans, alien}},
			"until a year, or undated":   {ChatFilters{MaxYear: 1995}, []string{heat, istanbul, undated}},
			"years":                      {ChatFilters{MinYear: 1995, MaxYear: 1997}, []string{heat, alien}},
			"year of two digits":         {ChatFilters{MaxYear: 95}, []string{heat, oceans, alien, istanbul, undated}},
			"everything together": {ChatFilters{
				Genres: []string{"Crime"}, Themes: []string{"heist"}, Moods: []string{"tense"}, Providers: []string{"netflix"}, Directors: []string{"mann"},
				Actors: []string{"pacino"}, Language: "en", MaxRuntime: 180, MinYear: 1990, MaxYear: 1999, MinScore: 50, ExcludeIDs: []int64{2},
			}, []string{heat}},
		} {
			got, err := r.GetChatCandidates(ctx, tc.filter, "US")
			must(t, err)
			films := filmsOf(got)
			if _, ok := r.(*MovieRepository); ok { // Neo4j returns them in any order
				slices.Sort(films)
				slices.Sort(tc.want)
			}
			want(t, name, films, tc.want)
		}
		got, err := r.GetChatCandidates(ctx, ChatFilters{Providers: []string{"Apple TV"}}, "TR")
		must(t, err)
		want(t, "provider in another country", filmsOf(got), []string{heat})
	})
}

func TestChatGetsTheBestTwenty(t *testing.T) {
	d, best := testData{}, []string{}
	for i := range 25 {
		title := fmt.Sprintf("film %02d", i)
		d.movies = append(d.movies, models.Movie{TMDBID: int64(i + 1), Title: title, CinovaScore: float64(90 - i)})
		if i < 20 {
			best = append(best, title)
		}
	}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r searchRepo) {
		got, err := r.GetChatCandidates(ctx, ChatFilters{}, "US")
		must(t, err)
		films := filmsOf(got)
		if _, ok := r.(*MovieRepository); ok {
			slices.Sort(films)
		}
		want(t, "films", films, best)
	})
}

// Text that would change the query if it were part of it finds nothing and does no harm
func TestHostileTexts(t *testing.T) {
	forBoth(t, toSearch, func(t *testing.T, ctx context.Context, r searchRepo) {
		for _, s := range []string{
			`') OR true OR ('`, `x' OR 1=1 //`, `"}) MATCH (x) DETACH DELETE x //`, "`$title`", `\' OR true //`,
			`' OR true --`, `'); DROP TABLE titles CASCADE; --`, `$1`, `?`, `{"Heat"}`, "\x00",
		} {
			for field, f := range map[string]SearchFilter{
				"title": {Title: s}, "topics": {Topics: []string{s}}, "people": {People: []string{s}},
				"providers": {Providers: []string{s}}, "genres": {Genres: [][]string{{s}}}, "media type": {MediaType: s},
			} {
				got, err := r.SearchTitles(ctx, f, "US", 20)
				_, postgres := r.(*PostgresRepository)
				if len(got) != 0 || (err != nil) != (postgres && field == "media type") {
					t.Errorf("search, %s %q: %q, %v", field, s, namesOf(got), err)
				}
			}
			for field, f := range map[string]ChatFilters{
				"genres": {Genres: []string{s}}, "themes": {Themes: []string{s}}, "moods": {Moods: []string{s}}, "providers": {Providers: []string{s}},
				"directors": {Directors: []string{s}}, "actors": {Actors: []string{s}}, "language": {Language: s},
			} {
				if got, err := r.GetChatCandidates(ctx, f, "US"); err != nil || len(got) != 0 {
					t.Errorf("chat, %s %q: %q, %v", field, s, filmsOf(got), err)
				}
			}
			found, err := r.SearchTitles(ctx, SearchFilter{Providers: []string{"netflix"}}, s, 20)
			must(t, err)
			want(t, "search in the country "+s, namesOf(found), []string{})
			candidates, err := r.GetChatCandidates(ctx, ChatFilters{Providers: []string{"netflix"}}, s)
			must(t, err)
			want(t, "chat in the country "+s, filmsOf(candidates), []string{})
			uc, err := r.GetUserChatContext(ctx, "x"+s[1:], "User")
			must(t, err)
			want(t, "themes of nobody", len(uc.TopThemes)+len(uc.SavedTitles), 0)
		}
		all, err := r.SearchTitles(ctx, SearchFilter{}, "US", 20)
		must(t, err)
		want(t, "titles afterwards", len(all), 6)
	})
}

func TestTextsThatPostgresRefuses(t *testing.T) {
	r, ctx := postgresWith(t, toSearch), context.Background()
	const bad = "\x00\xff"
	for name, tc := range map[string]struct {
		filter SearchFilter
		want   []string
	}{
		"title":     {SearchFilter{Title: "He" + bad + "at"}, []string{heat}},
		"genre":     {SearchFilter{Genres: [][]string{{"cri" + bad + "me", bad}}}, []string{heat, oceans}},
		"topic":     {SearchFilter{Topics: []string{"hei" + bad + "st", bad}}, []string{heat}},
		"person":    {SearchFilter{People: []string{"al " + bad + "pacino"}}, []string{heat}},
		"nobody":    {SearchFilter{People: []string{"al pacino", bad}}, []string{}},
		"provider":  {SearchFilter{Providers: []string{"net" + bad + "flix", bad}}, []string{heat}},
		"only that": {SearchFilter{Genres: [][]string{{bad}}}, []string{}},
	} {
		got, err := r.SearchTitles(ctx, tc.filter, "U"+bad+"S", 20)
		must(t, err)
		want(t, "search, "+name, namesOf(got), tc.want)
	}
	for name, tc := range map[string]struct {
		filter ChatFilters
		want   []string
	}{
		"genre":    {ChatFilters{Genres: []string{"Cri" + bad + "me", bad}}, []string{heat, oceans}},
		"theme":    {ChatFilters{Themes: []string{"hei" + bad + "st", bad}}, []string{heat}},
		"mood":     {ChatFilters{Moods: []string{"play" + bad + "ful", bad}}, []string{oceans}},
		"provider": {ChatFilters{Providers: []string{"net" + bad + "flix", bad}}, []string{heat}},
		"director": {ChatFilters{Directors: []string{"ma" + bad + "nn", bad}}, []string{heat}},
		"actor":    {ChatFilters{Actors: []string{"paci" + bad + "no", bad}}, []string{heat}},
		"language": {ChatFilters{Language: "t" + bad + "r"}, []string{istanbul}},
	} {
		got, err := r.GetChatCandidates(ctx, tc.filter, "U"+bad+"S")
		must(t, err)
		want(t, "chat, "+name, filmsOf(got), tc.want)
	}
}

func TestUserChatContext(t *testing.T) {
	theme := func(names ...string) (out []models.Theme) {
		for _, name := range names {
			out = append(out, models.Theme{Name: name, Score: 1})
		}
		return out
	}
	film := func(id int64, themes ...string) models.Movie {
		return models.Movie{TMDBID: id, Title: fmt.Sprintf("film %d", id), Themes: theme(themes...), Moods: []models.Mood{{Name: "a mood", Score: 1}}}
	}
	did := func(ownerType, ownerID, kind, mediaType string, id int64, score float64) userAction {
		return userAction{ownerType: ownerType, ownerID: ownerID, kind: kind, mediaType: mediaType, tmdbID: id, score: score}
	}
	d := testData{
		movies: []models.Movie{
			film(1, "one", "two", "three", "four", "five", "six"), film(2, "two", "three", "four", "five", "six"), film(3, "three", "four", "five", "six"),
			film(4, "four", "five", "six"), film(5, "five", "six"), film(6, "six"), film(7), film(8, "twice"), film(9, "once"),
		},
		shows: []models.TVShow{{TMDBID: 1, Name: "a show", Themes: theme("of a show")}},
		users: []string{"idle"},
		actions: []userAction{
			did("User", "ann", "RATED", "movie", 1, 1), did("User", "ann", "RATED", "movie", 2, -1), // a disliked film counts too
			did("User", "ann", "SAVED", "movie", 3, 0), did("User", "ann", "SAVED", "movie", 6, 0), did("User", "ann", "SAVED", "movie", 4, 0),
			did("User", "ann", "SAVED", "movie", 5, 0), did("User", "ann", "SAVED", "movie", 9, 0), did("User", "ann", "SAVED", "movie", 7, 0),
			did("User", "ann", "SAVED", "tv", 1, 0),
			did("Session", "phone", "RATED", "movie", 9, 1), did("Session", "phone", "SAVED", "movie", 8, 0), did("Session", "phone", "RATED", "movie", 8, 1),
			did("Session", "phone", "DISMISSED", "movie", 6, 0), did("Session", "phone", "SAVED", "tv", 1, 0),
			did("Session", "phone", "SAVED", "movie", 100, 0), // is not loaded
		},
	}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r searchRepo) {
		contextOf := func(ownerID, ownerType string) *UserChatContext {
			t.Helper()
			uc, err := r.GetUserChatContext(ctx, ownerID, ownerType)
			must(t, err)
			return uc
		}
		want(t, "account", *contextOf("ann", "User"), UserChatContext{
			TopThemes:   []string{"six", "five", "four", "three", "two"},
			SavedTitles: []string{"film 7", "film 9", "film 5", "film 4", "film 6"},
		})
		want(t, "session", *contextOf("phone", "Session"), UserChatContext{TopThemes: []string{"twice", "once"}, SavedTitles: []string{"film 8"}})
		for _, id := range []string{"idle", "nobody", ""} {
			uc := contextOf(id, "User")
			want(t, "without an action: "+id, len(uc.TopThemes)+len(uc.SavedTitles), 0)
		}
	})

	// Neo4j has no rule for themes that are equally frequent, or for films saved at the same moment
	r := postgresWith(t, testData{movies: []models.Movie{film(2, "b", "C", "a"), film(1)}, actions: []userAction{
		{ownerType: "User", ownerID: "ann", kind: "SAVED", mediaType: "movie", tmdbID: 2, at: testsBegan},
		{ownerType: "User", ownerID: "ann", kind: "SAVED", mediaType: "movie", tmdbID: 1, at: testsBegan},
	}})
	uc, err := r.GetUserChatContext(context.Background(), "ann", "User")
	must(t, err)
	want(t, "ties", *uc, UserChatContext{TopThemes: []string{"C", "a", "b"}, SavedTitles: []string{"film 1", "film 2"}})
}

func TestFailedSearchIsAnError(t *testing.T) {
	r := postgresWith(t, testData{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, search := r.SearchTitles(ctx, SearchFilter{}, "US", 20)
	_, chat := r.GetChatCandidates(ctx, ChatFilters{}, "US")
	_, user := r.GetUserChatContext(ctx, "ann", "User")
	for _, err := range []error{search, chat, user} {
		want(t, fmt.Sprint(err), errors.Is(err, context.Canceled), true)
	}
}
