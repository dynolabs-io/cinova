package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

type ingestRepo interface {
	UpsertMovie(ctx context.Context, m *models.Movie) error
	UpsertTVShow(ctx context.Context, s *models.TVShow) error
	UpsertProvider(ctx context.Context, tmdbID int, mediaType string, providers []models.Provider, country string) error
	UpsertTheme(ctx context.Context, tmdbID int, name string, score float64, mediaType string) error
	UpsertMood(ctx context.Context, tmdbID int, name string, score float64, mediaType string) error
	UpsertMovieAward(ctx context.Context, tmdbID int64, award models.Award) error
	UpdateMovieEnrichmentText(ctx context.Context, tmdbID int64, cinovaSynopsis, cinovaEditorial string) error
	UpdateTVShowEnrichmentText(ctx context.Context, tmdbID int64, cinovaSynopsis, cinovaEditorial string) error
	UpsertInfluenceRelationship(ctx context.Context, directorName, influencerName string) error
	AddDirectorInfluence(ctx context.Context, weight float64) error
	GetMoviesWithoutSynopsis(ctx context.Context, triedBefore time.Time, limit int) ([]models.Movie, error)
	GetTVShowsWithoutSynopsis(ctx context.Context, triedBefore time.Time, limit int) ([]models.TVShow, error)
	MarkEnrichmentTried(ctx context.Context, label string, tmdbIDs []int64, at time.Time) error
	LoadPosition(ctx context.Context, load string, since time.Time) (int, time.Time, error)
	SaveLoadPosition(ctx context.Context, load string, startedAt time.Time, lastID int) error
	ForgetLoads(ctx context.Context, loads []string) error
	SampleQuality(ctx context.Context, n int) (*QualityReport, error)
	AssessEnrichedMovies(ctx context.Context, n int) (*AssessmentReport, error)
	AssessEnrichedTVShows(ctx context.Context, n int) (*AssessmentReport, error)
	GetMoviesWithoutVerticalTrailer(ctx context.Context, limit int) ([]models.Movie, error)
	SetVerticalTrailerKey(ctx context.Context, tmdbID int, verticalKey string) error
	GetMoviesWithoutPlot(ctx context.Context, limit int) ([]models.Movie, error)
	UpdateMoviePlotSummary(ctx context.Context, tmdbID int64, plotSummary string) error
}

var _, _ ingestRepo = (*PostgresRepository)(nil), (*MovieRepository)(nil)

// stored returns what a database holds: a line for the fields of each title and one for each
// genre, person, provider and so on that belongs to it.
func stored(t *testing.T, r ingestRepo) []string {
	t.Helper()
	ctx := context.Background()
	var films []models.Movie
	var shows []models.TVShow
	var out []string
	switch r := r.(type) {
	case *PostgresRepository:
		var err error
		films, err = readTitles(ctx, r, movieFields, `SELECT `+movieColumns+` FROM titles t WHERE t.media_type = 'movie'`)
		must(t, err)
		shows, err = readTitles(ctx, r, showFields, `SELECT `+showColumns+` FROM titles t WHERE t.media_type = 'tv'`)
		must(t, err)
		out = lines(t, r, `
			SELECT concat_ws('|', media_type, tmdb_id, 'genre', id, name) FROM title_genres JOIN genres ON id = genre_id
			UNION ALL SELECT concat_ws('|', media_type, tmdb_id, 'keyword', k->>'id', k->>'name') FROM titles, jsonb_array_elements(keywords) k
			UNION ALL SELECT concat_ws('|', media_type, tmdb_id, kind, name) FROM title_tags JOIN tags ON id = tag_id
			UNION ALL SELECT concat_ws('|', media_type, x.tmdb_id, role, p.tmdb_id, name, profile_path, character, billing)
				FROM title_people x JOIN people p ON p.tmdb_id = person_id
			UNION ALL SELECT concat_ws('|', media_type, tmdb_id, 'provider', country, type, provider_id, name, logo_path, display_priority)
				FROM title_providers JOIN providers USING (provider_id)
			UNION ALL SELECT concat_ws('|', media_type, tmdb_id, 'award', is_nomination::text, award_id, award_name, ceremony_name, year, recipient_name)
				FROM title_awards JOIN awards ON wikidata_id = award_id`)
	case *MovieRepository:
		title := ` RETURN (CASE WHEN n:Movie THEN 'movie' ELSE 'tv' END) + '|' + n.tmdb_id + `
		person := `'|' + p.tmdb_id + '|' + p.name + '|' + p.profile_path + '|' + `
		records, err := r.driver.RunQuery(ctx, `
			MATCH (n)-[:IN_GENRE]->(g)`+title+`'|genre|' + g.id + '|' + g.name AS line
			UNION ALL MATCH (n)-[:HAS_KEYWORD]->(k)`+title+`'|keyword|' + k.id + '|' + k.name AS line
			UNION ALL MATCH (n)-[:HAS_THEME]->(x)`+title+`'|theme|' + x.name AS line
			UNION ALL MATCH (n)-[:HAS_MOOD]->(x)`+title+`'|mood|' + x.name AS line
			UNION ALL MATCH (n)<-[a:ACTED_IN]-(p)`+title+`'|cast' + `+person+`a.character + '|' + a.order AS line
			UNION ALL MATCH (n)<-[:DIRECTED]-(p)`+title+`(CASE WHEN n:Movie THEN '|director' ELSE '|creator' END) + `+person+`'|0' AS line
			UNION ALL MATCH (n)-[a:AVAILABLE_ON]->(p)`+title+`'|provider|' + a.country + '|' + a.type + '|' + p.provider_id + '|'
				+ p.provider_name + '|' + p.logo_path + '|' + p.display_priority AS line
			UNION ALL MATCH (n)-[x:HAS_WON|HAS_NOMINATION]->(a)`+title+`'|award|' + (type(x) = 'HAS_NOMINATION') + '|' + a.wikidata_id + '|'
				+ a.award_name + '|' + a.ceremony_name + '|' + x.year + '|' + x.recipient_name AS line`, nil)
		must(t, err)
		for _, rec := range records {
			out = append(out, strVal(rec.AsMap()["line"]))
		}
		records, err = r.driver.RunQuery(ctx, `MATCH (n) WHERE n:Movie OR n:TVShow RETURN n, n:Movie AS film`, nil)
		must(t, err)
		for _, rec := range records {
			if n := rec.AsMap(); boolVal(n["film"]) {
				films = append(films, *movieNodeToModel(n["n"]))
			} else {
				shows = append(shows, *tvNodeToModel(n["n"]))
			}
		}
	}
	out = append(out, asStored(films, shows)...)
	slices.Sort(out)
	return out
}

// asStored is what stored returns for a database with these titles.
func asStored(films []models.Movie, shows []models.TVShow) []string {
	out := []string{}
	add := func(m models.Movie, creators []models.Person) {
		line := func(values ...any) {
			parts := []string{m.MediaType, fmt.Sprint(m.TMDBID)}
			for _, v := range values {
				parts = append(parts, fmt.Sprint(v))
			}
			out = append(out, strings.Join(parts, "|"))
		}
		for _, x := range m.Genres {
			line("genre", x.ID, x.Name)
		}
		for _, x := range m.Keywords {
			line("keyword", x.ID, x.Name)
		}
		for _, x := range m.Themes {
			line("theme", x.Name)
		}
		for _, x := range m.Moods {
			line("mood", x.Name)
		}
		for role, people := range map[string][]models.Person{"cast": m.Cast, "director": m.Directors, "creator": creators} {
			for _, p := range people {
				line(role, p.TMDBID, p.Name, p.ProfilePath, p.Role, p.Order)
			}
		}
		for _, p := range m.Providers {
			line("provider", p.Country, p.Type, p.ProviderID, p.ProviderName, p.LogoPath, p.DisplayPriority)
		}
		for _, a := range m.Awards {
			line("award", a.IsNomination, a.WikidataID, a.AwardName, a.CeremonyName, a.Year, a.RecipientName)
		}
	}
	fields := func(title any) {
		text, _ := json.Marshal(title)
		out = append(out, string(text))
	}
	for _, m := range films {
		add(m, nil)
		m.Genres, m.Keywords, m.Themes, m.Moods, m.Cast, m.Directors, m.Providers, m.Awards = nil, nil, nil, nil, nil, nil, nil, nil
		if m.VerticalTrailerYouTubeKey == "NOT_FOUND" {
			m.VerticalTrailerYouTubeKey = ""
		}
		fields(m)
	}
	for _, s := range shows {
		add(models.Movie{MediaType: "tv", TMDBID: s.TMDBID, Genres: s.Genres, Keywords: s.Keywords, Themes: s.Themes,
			Moods: s.Moods, Cast: s.Cast, Providers: s.Providers}, s.Creators)
		s.Genres, s.Keywords, s.Themes, s.Moods, s.Cast, s.Creators, s.Providers = nil, nil, nil, nil, nil, nil, nil
		fields(s)
	}
	slices.Sort(out)
	return out
}

// wantStored compares line by line: a whole database in one message cannot be read.
func wantStored(t *testing.T, what string, r ingestRepo, films []models.Movie, shows []models.TVShow) {
	t.Helper()
	wantLines(t, what, stored(t, r), asStored(films, shows))
}

func wantLines(t *testing.T, what string, got, expected []string) {
	t.Helper()
	for _, line := range got {
		if !slices.Contains(expected, line) {
			t.Errorf("%s: unexpected %s", what, line)
		}
	}
	for _, line := range expected {
		if !slices.Contains(got, line) {
			t.Errorf("%s: missing %s", what, line)
		}
	}
	want(t, what+": lines", len(got), len(expected))
}

// allRows returns the rows of all tables of titles, with every column.
func allRows(t *testing.T, r *PostgresRepository) []string {
	t.Helper()
	out := lines(t, r, `SELECT 'tag ' || (to_jsonb(x) - 'tag_id' || (to_jsonb(g) - 'id'))::text FROM title_tags x JOIN tags g ON g.id = x.tag_id ORDER BY 1`)
	for _, table := range []string{"titles", "title_search", "genres", "title_genres", "people", "title_people", "awards", "title_awards",
		"providers", "title_providers", "influences", "full_loads"} {
		out = append(out, lines(t, r, `SELECT '`+table+` ' || to_jsonb(x)::text FROM `+table+` x ORDER BY 1`)...)
	}
	return out
}

// changeFields gives every field of a title another value, except its key and the lists.
func changeFields(title any) {
	v := reflect.ValueOf(title).Elem()
	for i := range v.NumField() {
		if slices.Contains([]string{"TMDBID", "MediaType", "VerticalTrailerYouTubeKey"}, v.Type().Field(i).Name) {
			continue
		}
		switch f := v.Field(i); f.Kind() {
		case reflect.String:
			f.SetString(f.String() + " 2")
		case reflect.Int, reflect.Int64:
			f.SetInt(f.Int() + 1)
		case reflect.Float64:
			f.SetFloat(f.Float() + 1)
		case reflect.Bool:
			f.SetBool(!f.Bool())
		case reflect.Pointer:
			score := f.Elem().Float() + 1
			f.Set(reflect.ValueOf(&score))
		}
	}
}

func TestStoreTitlesAgain(t *testing.T) {
	forBoth(t, testData{}, func(t *testing.T, ctx context.Context, r ingestRepo) {
		film, show := fullMovie, fullShow
		film.Themes, film.Moods, film.Awards, film.VerticalTrailerYouTubeKey = nil, nil, nil, "" // have methods of their own
		show.Themes, show.Moods, show.Keywords = nil, nil, nil                                   // Neo4j has no keywords of shows
		store := func(what string) {
			t.Helper()
			for _, m := range []models.Movie{bareMovie, film} {
				must(t, r.UpsertMovie(ctx, &m))
			}
			for _, s := range []models.TVShow{bareShow, show} {
				must(t, r.UpsertTVShow(ctx, &s))
			}
			wantStored(t, what, r, []models.Movie{film, bareMovie}, []models.TVShow{show, bareShow})
		}
		store("new")
		store("the same again")

		changeFields(&film)
		changeFields(&show)
		film.SpokenLanguages = []string{"Türkçe"}
		drama, crime := models.Genre{ID: 18, Name: "Dramas"}, models.Genre{ID: 80, Name: "Crimes"}
		pacino := models.Person{TMDBID: 1158, Name: "Al Pacino", ProfilePath: "/p2.jpg", Role: "Vincent", Order: 3}
		netflix2 := models.Provider{ProviderID: 8, ProviderName: "Netflix 2", LogoPath: "/n2.jpg", DisplayPriority: 7, Type: "flatrate", Country: "US"}
		film.Genres, show.Genres = []models.Genre{drama, crime, {ID: 1, Name: "New"}}, []models.Genre{drama}
		film.Keywords = append([]models.Keyword{{ID: 9, Name: "new"}}, film.Keywords...)
		film.Cast, show.Cast = []models.Person{pacino, {TMDBID: 5, Name: "Val Kilmer", Order: 1}}, []models.Person{pacino}
		mann, apple, blu := film.Directors[0], rentUS, inTR
		mann.ProfilePath, apple.DisplayPriority, blu.LogoPath = "/m2.jpg", 9, "/b2.jpg"
		film.Directors = []models.Person{{TMDBID: 5, Name: "Val Kilmer"}, mann}
		film.Providers, show.Providers = []models.Provider{apple, blu, netflix2}, []models.Provider{netflix2}
		store("everything changed")
	})
}

func TestWhatAnEmptyFieldErases(t *testing.T) {
	show := fullShow
	show.Keywords = nil // Neo4j does not have them
	forBoth(t, testData{movies: []models.Movie{fullMovie}, shows: []models.TVShow{show}}, func(t *testing.T, ctx context.Context, r ingestRepo) {
		must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: 949, Title: "Heat", CinovaScore: 70}))
		must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: 949, Name: "The Expanse", CinovaScore: 71}))
		f, s := fullMovie, show
		wantStored(t, "after a title without anything", r, []models.Movie{{
			TMDBID: 949, MediaType: "movie", Title: "Heat", CinovaScore: 70,
			IMDbScore: f.IMDbScore, RTScore: f.RTScore, MetacriticScore: f.MetacriticScore,
			Genres: f.Genres, Keywords: f.Keywords, Themes: f.Themes, Moods: f.Moods, Cast: f.Cast, Directors: f.Directors,
			Providers: f.Providers, Awards: f.Awards, PlotSummary: f.PlotSummary, CinovaSynopsis: f.CinovaSynopsis,
			CinovaEditorial: f.CinovaEditorial, VerticalTrailerYouTubeKey: f.VerticalTrailerYouTubeKey,
		}}, []models.TVShow{{
			TMDBID: 949, MediaType: "tv", Name: "The Expanse", CinovaScore: 71, TrailerYouTubeKey: s.TrailerYouTubeKey,
			Genres: s.Genres, Themes: s.Themes, Moods: s.Moods, Cast: s.Cast, Creators: s.Creators, Providers: s.Providers,
			PlotSummary: s.PlotSummary, CinovaSynopsis: s.CinovaSynopsis, CinovaEditorial: s.CinovaEditorial,
		}})
	})
}

func TestNamedTwiceInOneTitle(t *testing.T) {
	forBoth(t, testData{}, func(t *testing.T, ctx context.Context, r ingestRepo) {
		person := func(id int64, name, role string, order int) models.Person {
			return models.Person{TMDBID: id, Name: name, Role: role, Order: order}
		}
		as := func(p models.Provider, offer string) models.Provider {
			p.Type = offer
			return p
		}
		film := models.Movie{TMDBID: 1, MediaType: "movie", Title: "Twins",
			Genres:    []models.Genre{{ID: 18, Name: "old"}, {ID: 80, Name: "Crime"}, {ID: 18, Name: "Drama"}},
			Keywords:  []models.Keyword{{ID: 1, Name: "twins"}, {ID: 1, Name: "twins"}},
			Cast:      []models.Person{person(7, "Ann", "first twin", 1), person(3, "Bob", "Bob", 2), person(7, "Ann", "second twin", 5)},
			Directors: []models.Person{person(7, "Ann", "herself", 4), person(7, "Ann", "herself", 4)},
			Providers: []models.Provider{inUS, as(inUS, "rent"), as(inUS, "buy"), inUS},
		}
		must(t, r.UpsertMovie(ctx, &film))
		film.Genres, film.Keywords, film.Cast, film.Directors, film.Providers = film.Genres[1:], film.Keywords[1:], film.Cast[1:], []models.Person{person(7, "Ann", "", 0)}, film.Providers[1:]
		wantStored(t, "the last one counts", r, []models.Movie{film}, nil)
	})
}

// In Neo4j genres and people were only added, and a creator lost the picture.
func TestListsAreReplacedInPostgres(t *testing.T) {
	r := postgresWith(t, testData{movies: []models.Movie{fullMovie}, shows: []models.TVShow{fullShow}})
	ctx := context.Background()
	film, show := fullMovie, fullShow
	film.Genres = []models.Genre{{ID: 10751, Name: "Family"}, {ID: 18, Name: "Drama"}}
	film.Keywords = []models.Keyword{{ID: 3, Name: "coffee"}}
	film.Cast = []models.Person{{TMDBID: 380, Name: "Robert De Niro", Role: "Neil", Order: 0}}
	film.Directors = nil
	film.Providers = []models.Provider{inUS}
	must(t, r.UpsertMovie(ctx, &film))
	film.Directors = fullMovie.Directors
	film.Providers = []models.Provider{inUS, inTR} // the other country stays

	anna, mark := models.Person{TMDBID: 12, Name: "Anna", ProfilePath: "/anna.jpg", Role: "Drummer", Order: 1}, fullShow.Creators[0]
	mark.Name = "Mark R. Fergus"
	show.Cast = []models.Person{anna}
	show.Creators = []models.Person{{TMDBID: 12, Name: "Anna", Role: "herself", Order: 4}, {TMDBID: mark.TMDBID, Name: mark.Name}}
	show.Keywords = nil
	must(t, r.UpsertTVShow(ctx, &show))
	show.Creators = []models.Person{{TMDBID: 12, Name: "Anna", ProfilePath: "/anna.jpg"}, mark}
	show.Keywords = fullShow.Keywords
	wantStored(t, "lists", r, []models.Movie{film}, []models.TVShow{show})
}

// storeAll writes titles with all methods that write something of a title.
func storeAll(t *testing.T, r *PostgresRepository, d testData) {
	t.Helper()
	ctx := context.Background()
	tags := func(mediaType string, id int64, themes []models.Theme, moods []models.Mood) {
		for _, x := range themes {
			must(t, r.UpsertTheme(ctx, int(id), x.Name, x.Score, mediaType))
		}
		for _, x := range moods {
			must(t, r.UpsertMood(ctx, int(id), x.Name, x.Score, mediaType))
		}
	}
	for _, m := range d.movies {
		must(t, r.UpsertMovie(ctx, &m))
		tags("movie", m.TMDBID, m.Themes, m.Moods)
		for _, a := range m.Awards {
			must(t, r.UpsertMovieAward(ctx, m.TMDBID, a))
		}
		must(t, r.SetVerticalTrailerKey(ctx, int(m.TMDBID), m.VerticalTrailerYouTubeKey))
		must(t, r.UpdateMovieEnrichmentText(ctx, m.TMDBID, m.CinovaSynopsis, m.CinovaEditorial))
		must(t, r.UpdateMoviePlotSummary(ctx, m.TMDBID, m.PlotSummary))
		for _, p := range m.Providers {
			if p.ProviderID == inTR.ProviderID {
				must(t, r.UpsertProvider(ctx, int(m.TMDBID), "movie", []models.Provider{p}, p.Country))
			}
		}
	}
	for _, s := range d.shows {
		must(t, r.UpsertTVShow(ctx, &s))
		tags("tv", s.TMDBID, s.Themes, s.Moods)
		must(t, r.UpdateTVShowEnrichmentText(ctx, s.TMDBID, s.CinovaSynopsis, s.CinovaEditorial))
	}
}

// addBadBytes appends to every text what PostgreSQL refuses.
func addBadBytes(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(v.String() + "\x00\xff")
	case reflect.Struct:
		for i := range v.NumField() {
			addBadBytes(v.Field(i))
		}
	case reflect.Slice:
		for i := range v.Len() {
			addBadBytes(v.Index(i))
		}
	}
}

func TestEveryColumnIsWritten(t *testing.T) {
	d := testData{movies: []models.Movie{fullMovie, bareMovie}, shows: []models.TVShow{fullShow, bareShow}}
	expected := allRows(t, postgresWith(t, d))

	r := postgresWith(t, testData{})
	storeAll(t, r, d)
	wantLines(t, "rows", allRows(t, r), expected)

	var bad testData
	for _, c := range [][2]any{{d.movies, &bad.movies}, {d.shows, &bad.shows}} { // a copy, so that the lists are not shared
		text, err := json.Marshal(c[0])
		must(t, err)
		must(t, json.Unmarshal(text, c[1]))
		addBadBytes(reflect.ValueOf(c[1]).Elem())
	}
	r = postgresWith(t, testData{})
	storeAll(t, r, bad)
	wantLines(t, "rows of texts with bad bytes", allRows(t, r), expected)
}

func TestProvidersOfOneCountry(t *testing.T) {
	film, show := fullMovie, fullShow
	show.Keywords = nil
	d := testData{movies: []models.Movie{film}, shows: []models.TVShow{show}}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r ingestRepo) {
		film, show := film, show
		check := func(what string) {
			t.Helper()
			wantStored(t, what, r, []models.Movie{film}, []models.TVShow{show})
		}
		elsewhere, inDE := rentUS, inUS
		elsewhere.Country, inDE.Country = "", "DE"
		must(t, r.UpsertProvider(ctx, 949, "movie", []models.Provider{elsewhere}, "US"))
		film.Providers = []models.Provider{rentUS, inTR}
		check("replaced in one country")
		must(t, r.UpsertProvider(ctx, 949, "tv", []models.Provider{inDE}, "DE"))
		show.Providers = []models.Provider{inUS, inDE}
		check("another country")
		must(t, r.UpsertProvider(ctx, 949, "tv", nil, "US"))
		show.Providers = []models.Provider{inDE}
		check("no longer in a country")
		must(t, r.UpsertProvider(ctx, 1, "movie", []models.Provider{inUS}, "US"))
		check("a title that is not loaded")
	})
}

func TestThemesMoodsAndAwards(t *testing.T) {
	film, show := fullMovie, fullShow
	show.Keywords = nil
	d := testData{movies: []models.Movie{film}, shows: []models.TVShow{show}}
	forBoth(t, d, func(t *testing.T, ctx context.Context, r ingestRepo) {
		film, show := film, show
		must(t, r.UpsertTheme(ctx, 949, "Heist", 0.3, "movie")) // has it with another score
		must(t, r.UpsertMood(ctx, 949, "Heist", 0.5, "movie"))
		must(t, r.UpsertTheme(ctx, 949, "Space", 0.6, "tv"))
		must(t, r.UpsertTheme(ctx, 1, "Heist", 0.9, "movie")) // not loaded
		film.Moods, show.Themes = append(slices.Clone(film.Moods), models.Mood{Name: "Heist"}), append(slices.Clone(show.Themes), models.Theme{Name: "Space"})

		won := models.Award{WikidataID: "Q1", AwardName: "Best Picture", CeremonyName: "The Awards", Year: 1997, RecipientName: "Mann"}
		nominated := models.Award{WikidataID: "Q1", AwardName: "Best Picture", CeremonyName: "The Awards", Year: 1998, IsNomination: true}
		for _, a := range []models.Award{won, nominated} {
			must(t, r.UpsertMovieAward(ctx, 949, a))
			must(t, r.UpsertMovieAward(ctx, 1, a)) // not loaded
		}
		film.Awards = []models.Award{won, nominated}
		wantStored(t, "themes, moods and awards", r, []models.Movie{film}, []models.TVShow{show})

		if r, ok := r.(*PostgresRepository); ok {
			want(t, "a score for each title", lines(t, r, `SELECT concat_ws(' ', media_type, kind, score) FROM title_tags JOIN tags ON id = tag_id WHERE name = 'Heist' ORDER BY 1`),
				[]string{"movie mood 0.5", "movie theme 0.3", "tv theme 0.9"})
		}
	})
}

func TestOnlyFilmsAndShows(t *testing.T) {
	r := postgresWith(t, testData{movies: []models.Movie{fullMovie}, shows: []models.TVShow{fullShow}})
	ctx, before := context.Background(), allRows(t, r)
	for _, mediaType := range []string{"", "tvshow", "Movie"} {
		for what, err := range map[string]error{
			"UpsertProvider":      r.UpsertProvider(ctx, 949, mediaType, nil, "US"),
			"UpsertTheme":         r.UpsertTheme(ctx, 949, "Space", 1, mediaType),
			"UpsertMood":          r.UpsertMood(ctx, 949, "Space", 1, mediaType),
			"MarkEnrichmentTried": r.MarkEnrichmentTried(ctx, mediaType, []int64{949}, time.Now()),
		} {
			if err == nil || !strings.HasPrefix(err.Error(), what+": unknown media type") {
				t.Errorf("%s with the media type %q: %v", what, mediaType, err)
			}
		}
	}
	must(t, r.UpsertTheme(ctx, 1, "Space", 1, "movie"))
	must(t, r.UpsertProvider(ctx, 1, "movie", []models.Provider{{ProviderID: 77, ProviderName: "New"}}, "US"))
	want(t, "themes of titles that are not loaded", lines(t, r, `SELECT name FROM tags WHERE name = 'Space'`), []string{})
	wantLines(t, "rows", allRows(t, r), before)
}

func TestAStopInTheMiddleLeavesTheOldTitle(t *testing.T) {
	r := postgresWith(t, testData{movies: []models.Movie{fullMovie}, shows: []models.TVShow{fullShow}})
	ctx, before := context.Background(), allRows(t, r)
	film, show := fullMovie, fullShow
	changeFields(&film)
	changeFields(&show)
	film.Genres, show.Genres = []models.Genre{{ID: 1, Name: "New"}}, []models.Genre{{ID: 1, Name: "New"}}
	film.Cast, show.Cast = []models.Person{{TMDBID: 5, Name: "New"}}, []models.Person{{TMDBID: 5, Name: "New"}}

	// The last table refuses the title
	_, err := r.pool.Exec(ctx, `ALTER TABLE title_providers ADD CHECK (type <> 'refused')`)
	must(t, err)
	refused := []models.Provider{{ProviderID: 1, ProviderName: "New", Type: "refused", Country: "US"}}
	film.Providers, show.Providers = refused, refused
	for what, err := range map[string]error{
		"film":      r.UpsertMovie(ctx, &film),
		"show":      r.UpsertTVShow(ctx, &show),
		"providers": r.UpsertProvider(ctx, 949, "movie", refused, "US"),
	} {
		if err == nil || !strings.Contains(err.Error(), "violates check constraint") {
			t.Errorf("%s: %v", what, err)
		}
	}
	wantLines(t, "after an error", allRows(t, r), before)

	// The program is stopped while the title waits in the middle
	film.Providers = nil
	other, err := r.pool.Begin(ctx)
	must(t, err)
	_, err = other.Exec(ctx, `LOCK TABLE people IN EXCLUSIVE MODE`)
	must(t, err)
	waiting := `SELECT count(*)::text FROM pg_locks WHERE relation = 'people'::regclass AND NOT granted`
	waitFor := func(n string) {
		t.Helper()
		for range 100 {
			if lines(t, r, waiting)[0] == n {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("not %s waiting", n)
	}
	short, stop := context.WithCancel(ctx)
	done := make(chan error)
	go func() { done <- r.UpsertMovie(short, &film) }()
	waitFor("1")
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("stopped film: %v", err)
	}
	waitFor("0") // the database has noticed it
	must(t, other.Rollback(ctx))
	wantLines(t, "after a stop", allRows(t, r), before)
	must(t, r.UpsertMovie(ctx, &film))
}

func TestEightWritersAtOnce(t *testing.T) {
	r := postgresWith(t, testData{})
	repeatOnlyFor(t, 0) // a deadlock must show here
	ctx := context.Background()
	var genres []models.Genre
	var people []models.Person
	var offers []models.Provider
	for i := range 20 {
		people = append(people, models.Person{TMDBID: int64(i + 1), Name: fmt.Sprint("Person ", i), Order: i})
		if i < 8 {
			genres = append(genres, models.Genre{ID: int64(i + 1), Name: fmt.Sprint("Genre ", i)})
			offers = append(offers, models.Provider{ProviderID: int64(i + 1), ProviderName: fmt.Sprint("Provider ", i), Type: "flatrate", Country: "US"})
		}
	}
	films, shows, ids := []models.Movie{}, []models.TVShow{}, []int64{}
	for i := range 15 {
		id, theme := int64(i+1), []models.Theme{{Name: "theme"}}
		ids = append(ids, id)
		films = append(films, models.Movie{TMDBID: id, MediaType: "movie", Title: fmt.Sprint("Film ", i), CinovaScore: 50,
			Genres: genres, Cast: people, Directors: people[:1], Providers: offers, Themes: theme})
		// Without genres, or everybody would wait there and never meet at the people
		shows = append(shows, models.TVShow{TMDBID: id, MediaType: "tv", Name: fmt.Sprint("Show ", i), CinovaScore: 50,
			Cast: people, Creators: people[:1], Providers: offers, Themes: theme})
	}
	must(t, r.UpsertInfluenceRelationship(ctx, "Somebody", people[0].Name))

	// All of them write all titles, with everything in an order of their own
	var writers sync.WaitGroup
	for w := range 8 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			rnd := rand.New(rand.NewSource(int64(w)))
			do := func(what string, err error) {
				if err != nil {
					t.Errorf("writer %d, %s: %v", w, what, err)
				}
			}
			for _, i := range rnd.Perm(len(films) * 2) {
				film, show := films[i/2], shows[i/2]
				g, c, p := shuffled(rnd, genres), shuffled(rnd, people), shuffled(rnd, offers)
				mediaType := "movie"
				if i%2 == 0 {
					film.Genres, film.Cast, film.Providers = g, c, p
					do("film", r.UpsertMovie(ctx, &film))
				} else {
					mediaType, show.Cast, show.Providers = "tv", c, p
					do("show", r.UpsertTVShow(ctx, &show))
				}
				id := int(film.TMDBID)
				do("theme", r.UpsertTheme(ctx, id, "theme", 1, mediaType))
				do("providers", r.UpsertProvider(ctx, id, mediaType, shuffled(rnd, offers), "US"))
				do("tried", r.MarkEnrichmentTried(ctx, mediaType, shuffled(rnd, ids), time.Now()))
				if i%5 == 0 {
					do("influence", r.AddDirectorInfluence(ctx, rnd.Float64())) // changes all titles
				}
			}
		}()
	}
	writers.Wait()
	must(t, r.AddDirectorInfluence(ctx, 0.1))
	for i := range films {
		films[i].CinovaScore, shows[i].CinovaScore = 60, 60
	}
	wantStored(t, "all titles are whole", r, films, shows)
}

func TestProvidersFromSeveralWritersAtOnce(t *testing.T) {
	r := postgresWith(t, testData{movies: []models.Movie{fullMovie}})
	repeatOnlyFor(t, 0)
	ctx := context.Background()
	for range 10 {
		var writers sync.WaitGroup
		for w := range 8 {
			writers.Add(1)
			go func() {
				defer writers.Done()
				offer := models.Provider{ProviderID: int64(100 + w), ProviderName: fmt.Sprint("Provider ", w), Type: "flatrate"}
				if err := r.UpsertProvider(ctx, 949, "movie", []models.Provider{offer}, "US"); err != nil {
					t.Error(err)
				}
			}()
		}
		writers.Wait()
		want(t, "providers: those of one writer", len(lines(t, r, `SELECT type FROM title_providers WHERE country = 'US'`)), 1)
	}
}

func shuffled[T any](rnd *rand.Rand, list []T) []T {
	out := slices.Clone(list)
	rnd.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func repeatOnlyFor(t *testing.T, limit time.Duration) {
	before := repeatFor
	repeatFor = limit
	t.Cleanup(func() { repeatFor = before })
}

// outage takes the database away from the repositories that connect through it.
type outage struct {
	down  atomic.Bool
	mu    sync.Mutex
	conns []net.Conn
}

func (o *outage) begin() {
	o.down.Store(true)
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, c := range o.conns {
		_ = c.Close()
	}
}

func (o *outage) end() { o.down.Store(false) }

// connect returns a repository with the database of r and a pool of its own.
func (o *outage) connect(t *testing.T, r *PostgresRepository) *PostgresRepository {
	t.Helper()
	cfg := r.pool.Config()
	cfg.MinConns = 0
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		if o.down.Load() {
			return nil, errors.New("refused by the test")
		}
		c, err := dial(ctx, network, address)
		if err == nil {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.conns = append(o.conns, c)
		}
		return c, err
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	must(t, err)
	t.Cleanup(pool.Close)
	return NewPostgresRepository(pool)
}

func TestALoadGoesOnAfterAnOutage(t *testing.T) {
	var away outage
	direct := postgresWith(t, testData{})
	r := away.connect(t, direct)
	var begun atomic.Int64
	var workers sync.WaitGroup
	end := make(chan struct{})
	for range 3 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				select {
				case <-end:
					return
				default:
				}
				film := fullMovie
				film.TMDBID = begun.Add(1)
				if err := r.UpsertMovie(context.Background(), &film); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	time.Sleep(300 * time.Millisecond)
	away.begin()
	time.Sleep(2 * time.Second)
	away.end()
	close(end) // each worker still has the film that it could not store
	workers.Wait()
	want(t, "films", lines(t, direct, `SELECT count(*)::text FROM titles`), []string{fmt.Sprint(begun.Load())})
}

func TestEveryJobWaitsForTheDatabase(t *testing.T) {
	var away outage
	r := away.connect(t, postgresWith(t, testData{movies: []models.Movie{fullMovie, bareMovie}, shows: []models.TVShow{fullShow, bareShow}}))
	ctx, now := context.Background(), time.Now()
	jobs := []struct {
		name string
		do   func() error
	}{
		{"UpsertMovie", func() error { return r.UpsertMovie(ctx, &fullMovie) }},
		{"UpsertTVShow", func() error { return r.UpsertTVShow(ctx, &fullShow) }},
		{"UpsertProvider", func() error { return r.UpsertProvider(ctx, 949, "movie", []models.Provider{rentUS}, "US") }},
		{"UpsertTheme", func() error { return r.UpsertTheme(ctx, 949, "Space", 0.5, "tv") }},
		{"UpsertMood", func() error { return r.UpsertMood(ctx, 949, "calm", 0.5, "movie") }},
		{"UpsertMovieAward", func() error {
			return r.UpsertMovieAward(ctx, 949, models.Award{WikidataID: "Q2", AwardName: "Best Sound"})
		}},
		{"UpdateMovieEnrichmentText", func() error { return r.UpdateMovieEnrichmentText(ctx, 949, "s", "e") }},
		{"UpdateTVShowEnrichmentText", func() error { return r.UpdateTVShowEnrichmentText(ctx, 949, "s", "e") }},
		{"UpsertInfluenceRelationship", func() error { return r.UpsertInfluenceRelationship(ctx, "Refn", "Michael Mann") }},
		{"AddDirectorInfluence", func() error { return r.AddDirectorInfluence(ctx, 0.10) }},
		{"MarkEnrichmentTried", func() error { return r.MarkEnrichmentTried(ctx, "movie", []int64{1}, now) }},
		{"SaveLoadPosition", func() error { return r.SaveLoadPosition(ctx, "movie", now, 500) }},
		{"ForgetLoads", func() error { return r.ForgetLoads(ctx, []string{"tv"}) }},
		{"SetVerticalTrailerKey", func() error { return r.SetVerticalTrailerKey(ctx, 949, "key") }},
		{"UpdateMoviePlotSummary", func() error { return r.UpdateMoviePlotSummary(ctx, 949, "plot 2") }},
		{"GetMoviesWithoutSynopsis", func() error { _, err := r.GetMoviesWithoutSynopsis(ctx, now, 5); return err }},
		{"GetTVShowsWithoutSynopsis", func() error { _, err := r.GetTVShowsWithoutSynopsis(ctx, now, 5); return err }},
		{"GetMoviesWithoutVerticalTrailer", func() error { _, err := r.GetMoviesWithoutVerticalTrailer(ctx, 5); return err }},
		{"GetMoviesWithoutPlot", func() error { _, err := r.GetMoviesWithoutPlot(ctx, 5); return err }},
		{"LoadPosition", func() error { _, _, err := r.LoadPosition(ctx, "movie", now); return err }},
	}
	away.begin()
	var running sync.WaitGroup
	for _, job := range jobs {
		running.Add(1)
		go func() {
			defer running.Done()
			if err := job.do(); err != nil {
				t.Errorf("%s: %v", job.name, err)
			}
		}()
	}
	time.Sleep(300 * time.Millisecond)
	away.end()
	running.Wait()

	// The answer can get lost after the work was done
	for _, job := range jobs {
		must(t, job.do())
		once := allRows(t, r)
		must(t, job.do())
		wantLines(t, job.name+" twice", allRows(t, r), once)
	}
}

func TestWhenRepeatingEnds(t *testing.T) {
	var away outage
	r := away.connect(t, postgresWith(t, testData{}))
	away.begin()
	check := func(what string, ctx context.Context, atLeast, atMost time.Duration) {
		t.Helper()
		start := time.Now()
		err := r.SaveLoadPosition(ctx, "movie", start, 1)
		if took := time.Since(start); err == nil || took < atLeast || took > atMost {
			t.Errorf("%s: %v after %s", what, err, took)
		}
	}
	short, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	check("the context ends", short, 100*time.Millisecond, 5*time.Second)
	repeatOnlyFor(t, time.Second)
	check("the time is over", context.Background(), 300*time.Millisecond, 5*time.Second)
}

func TestAFormerPrimary(t *testing.T) {
	var direct outage
	r := direct.connect(t, postgresWith(t, testData{}))
	repeatOnlyFor(t, 5*time.Second)
	ctx := context.Background()
	_, err := r.pool.Exec(ctx, `SET default_transaction_read_only = on`) // in the only connection of the pool
	must(t, err)
	must(t, r.SaveLoadPosition(ctx, "movie", time.Now(), 500))
	want(t, "position", lines(t, r, `SELECT last_id::text FROM full_loads`), []string{"500"})
}

// hangUp is a connection that the other side can end.
type hangUp struct {
	net.Conn
	now *atomic.Bool
}

func (c hangUp) Read(b []byte) (int, error) {
	if c.now.Load() {
		return 0, io.EOF
	}
	return c.Conn.Read(b)
}

func TestWhichErrorsAreRepeated(t *testing.T) {
	check := func(what string, err error, repeated bool) {
		t.Helper()
		if err == nil || passes(fmt.Errorf("wrapped: %w", err)) != repeated {
			t.Errorf("%s: repeated should be %v: %v", what, repeated, err)
		}
	}
	for _, code := range []string{"08000", "08006", "25006", "40001", "40P01", "57P01", "57P02", "57P03"} {
		check(code, &pgconn.PgError{Code: code}, true)
	}
	for _, code := range []string{"22003", "23505", "25P02", "42P01", "53300", "57014", "57P04"} {
		check(code, &pgconn.PgError{Code: code}, false)
	}
	check("connection reset", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, true)
	check("another error", errors.New("failed to encode"), false)

	// The errors that pgx really gives
	r := postgresWith(t, testData{})
	ctx := context.Background()
	_, err := pgx.Connect(ctx, "postgres://127.0.0.1:1/nobody-is-here")
	check("refused connection", err, true)
	cfg := r.pool.Config().ConnConfig
	cfg.Database = "no such database"
	_, err = pgx.ConnectConfig(ctx, cfg)
	check("unknown database", err, false)

	conn, err := pgx.ConnectConfig(ctx, r.pool.Config().ConnConfig)
	must(t, err)
	_, err = r.pool.Exec(ctx, `SELECT pg_terminate_backend($1, 5000)`, conn.PgConn().PID())
	must(t, err)
	_, err = conn.Exec(ctx, `SELECT 1`)
	check("ended connection", err, true)
	_, err = conn.Exec(ctx, `SELECT 1`)
	check("closed connection", err, true)

	var now atomic.Bool
	cfg = r.pool.Config().ConnConfig
	dial := cfg.DialFunc
	cfg.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := dial(ctx, network, address)
		return hangUp{c, &now}, err
	}
	conn, err = pgx.ConnectConfig(ctx, cfg)
	must(t, err)
	now.Store(true)
	_, err = conn.Exec(ctx, `SELECT 1`)
	check("connection without an answer", err, true)

	start := time.Now()
	check("a number that does not fit", r.UpsertMovie(ctx, &models.Movie{TMDBID: 1, Title: "Film", Runtime: 1 << 40}), false)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("an error that stays was repeated for %s", took)
	}
	r.pool.Close()
	check("closed pool", r.ForgetLoads(ctx, nil), false)
}

func TestTriesForASynopsis(t *testing.T) {
	forBoth(t, testData{}, func(t *testing.T, ctx context.Context, r ingestRepo) {
		_, inPostgres := r.(*PostgresRepository)
		movie, tv := "Movie", "TVShow"
		if inPostgres {
			movie, tv = "movie", "tv"
		}
		keywords := []models.Keyword{{ID: 1, Name: "Keyword"}}
		film := func(id int64, popularity float64) models.Movie {
			return models.Movie{TMDBID: id, MediaType: "movie", Title: "Film", Overview: "Text", Popularity: popularity, Keywords: keywords}
		}
		show := func(id int64, popularity float64) models.TVShow {
			s := models.TVShow{TMDBID: id, MediaType: "tv", Name: "Show", Overview: "Text", Popularity: popularity}
			if inPostgres { // Neo4j does not store them for shows
				s.Keywords = keywords
			}
			return s
		}
		bare := film(9, 99)
		bare.Overview = ""
		films, shows := []models.Movie{film(1, 5), film(2, 5), film(3, 5), film(4, 7), bare}, []models.TVShow{show(1, 5), show(2, 5), show(3, 6)}
		for _, m := range films {
			must(t, r.UpsertMovie(ctx, &m))
		}
		for _, s := range shows {
			must(t, r.UpsertTVShow(ctx, &s))
		}
		check := func(what string, triedBefore time.Time, limit int, wantFilms, wantShows []int64) {
			t.Helper()
			gotFilms, err := r.GetMoviesWithoutSynopsis(ctx, triedBefore, limit)
			must(t, err)
			gotShows, err := r.GetTVShowsWithoutSynopsis(ctx, triedBefore, limit)
			must(t, err)
			showIDs := []int64{}
			for _, s := range gotShows {
				showIDs = append(showIDs, s.TMDBID)
				if inPostgres { // Neo4j does not return them, not for films either
					want(t, what+", keywords of a show", s.Keywords, keywords)
				}
			}
			for _, m := range gotFilms {
				if inPostgres {
					want(t, what+", keywords of a film", m.Keywords, keywords)
				}
			}
			want(t, what+", films", ids(gotFilms), wantFilms)
			want(t, what+", shows", showIDs, wantShows)
		}
		now := time.Now()
		check("new", time.Time{}, 5, []int64{4, 1, 2, 3}, []int64{3, 1, 2})
		check("limit", time.Time{}, 2, []int64{4, 1}, []int64{3, 1})
		check("tried before", now, 5, []int64{}, []int64{})

		must(t, r.UpdateMovieEnrichmentText(ctx, 1, "Synopsis", ""))
		must(t, r.UpdateTVShowEnrichmentText(ctx, 2, "", "Editorial"))
		must(t, r.MarkEnrichmentTried(ctx, movie, []int64{1, 2, 4, 77}, now.Add(-time.Hour)))
		must(t, r.MarkEnrichmentTried(ctx, movie, []int64{3}, now.Add(-2*time.Hour)))
		must(t, r.MarkEnrichmentTried(ctx, tv, []int64{1, 2}, now))
		must(t, r.MarkEnrichmentTried(ctx, movie, nil, now))
		tried := film(4, 7)
		must(t, r.UpsertMovie(ctx, &tried)) // loaded again, that is no new try
		check("tried now", time.Time{}, 5, []int64{}, []int64{3})
		check("tried a minute ago", now.Add(-time.Minute), 5, []int64{3, 4, 2}, []int64{})

		must(t, r.MarkEnrichmentTried(ctx, movie, []int64{1, 3}, time.Time{}))
		check("forgotten", time.Time{}, 5, []int64{3}, []int64{3})
		films[0].CinovaSynopsis, shows[1].CinovaEditorial = "Synopsis", "Editorial"
		wantStored(t, "texts", r, films, shows)
	})

	r := postgresWith(t, testData{movies: []models.Movie{fullMovie}, shows: []models.TVShow{fullShow}})
	ctx := context.Background()
	must(t, r.UpdateMovieEnrichmentText(ctx, 949, "", ""))
	must(t, r.UpdateTVShowEnrichmentText(ctx, 949, "", ""))
	films, err := r.GetMoviesWithoutSynopsis(ctx, time.Time{}, 5)
	must(t, err)
	shows, err := r.GetTVShowsWithoutSynopsis(ctx, time.Time{}, 5)
	must(t, err)
	want(t, "keywords for the model", []any{films[0].Keywords, shows[0].Keywords}, []any{fullMovie.Keywords, fullShow.Keywords})
}

func ids(films []models.Movie) []int64 {
	out := []int64{}
	for _, m := range films {
		out = append(out, m.TMDBID)
	}
	return out
}

func TestTrailersAndPlotsByHand(t *testing.T) {
	forBoth(t, testData{}, func(t *testing.T, ctx context.Context, r ingestRepo) {
		films := []models.Movie{
			{TMDBID: 1, Title: "a", Popularity: 1, TrailerYouTubeKey: "t", WikidataID: "Q1"},
			{TMDBID: 2, Title: "b", Popularity: 3, TrailerYouTubeKey: "t", WikidataID: "Q2"},
			{TMDBID: 3, Title: "c", Popularity: 9},
			{TMDBID: 4, Title: "d", Popularity: 8, TrailerYouTubeKey: "t", WikidataID: "Q4", PlotSummary: "plot"},
		}
		show := models.TVShow{TMDBID: 2, MediaType: "tv", Name: "e", Popularity: 9, TrailerYouTubeKey: "t", WikidataID: "Q5"}
		for i := range films {
			films[i].MediaType, films[i].Keywords = "movie", []models.Keyword{{ID: 1, Name: "Keyword"}}
			must(t, r.UpsertMovie(ctx, &films[i]))
		}
		must(t, r.UpsertTVShow(ctx, &show))
		check := func(what string, get func(context.Context, int) ([]models.Movie, error), limit int, expected ...int64) {
			t.Helper()
			got, err := get(ctx, limit)
			must(t, err)
			want(t, what, ids(got), append([]int64{}, expected...))
			for _, m := range got {
				want(t, what+", keywords", len(m.Keywords), 0)
			}
		}
		check("no vertical trailer", r.GetMoviesWithoutVerticalTrailer, 9, 4, 2, 1)
		check("no vertical trailer, limit", r.GetMoviesWithoutVerticalTrailer, 2, 4, 2)
		must(t, r.SetVerticalTrailerKey(ctx, 2, "NOT_FOUND"))
		must(t, r.SetVerticalTrailerKey(ctx, 4, "vertical"))
		must(t, r.SetVerticalTrailerKey(ctx, 77, "vertical"))
		check("after the search", r.GetMoviesWithoutVerticalTrailer, 9, 1)

		check("no plot", r.GetMoviesWithoutPlot, 9, 2, 1)
		check("no plot, limit", r.GetMoviesWithoutPlot, 1, 2)
		must(t, r.UpdateMoviePlotSummary(ctx, 2, "Plot"))
		must(t, r.UpdateMoviePlotSummary(ctx, 1, "__no_plot__"))
		check("all have a plot", r.GetMoviesWithoutPlot, 9)
		films[0].PlotSummary, films[1].PlotSummary, films[3].VerticalTrailerYouTubeKey = "__no_plot__", "Plot", "vertical"
		wantStored(t, "at the end", r, films, []models.TVShow{show})
	})
}

func TestPositionOfALoad(t *testing.T) {
	forBoth(t, testData{}, func(t *testing.T, ctx context.Context, r ingestRepo) {
		began := time.Now().Add(-time.Hour).Truncate(time.Second)
		check := func(load string, since time.Time, expected int) {
			t.Helper()
			id, at, err := r.LoadPosition(ctx, load, since)
			must(t, err)
			if id != expected || (expected == 0 && !at.IsZero()) || (expected != 0 && !at.Equal(began)) {
				t.Errorf("%s: position %d of %s, want %d of %s", load, id, at, expected, began)
			}
		}
		check("movie", began, 0)
		must(t, r.SaveLoadPosition(ctx, "movie", began.Add(-time.Hour), 9000))
		must(t, r.SaveLoadPosition(ctx, "movie", began, 1000))
		check("movie", began.Add(-time.Minute), 1000)
		check("movie", began, 1000)
		check("movie", began.Add(time.Second), 0) // too old
		check("tv", began, 0)
		must(t, r.SaveLoadPosition(ctx, "tv", began, 7))
		must(t, r.ForgetLoads(ctx, nil))
		check("movie", began, 1000)
		must(t, r.ForgetLoads(ctx, []string{"movie", "other"}))
		check("movie", began, 0)
		check("tv", began, 7)
	})
}

func TestQualityReports(t *testing.T) {
	longText := strings.Repeat("word ", 260)
	d := testData{
		movies: []models.Movie{fullMovie, bareMovie,
			{TMDBID: 950, Title: "Ali", WikidataID: "Q2", CinovaSynopsis: "One. Two. Three.", CinovaEditorial: longText,
				Themes: []models.Theme{{Name: "Heist", Score: 0.9}}, Providers: []models.Provider{inTR}}},
		shows: []models.TVShow{fullShow, bareShow},
	}
	rate := func(failures, checks float64) float64 { return 1 - failures/checks }
	forBoth(t, d, func(t *testing.T, ctx context.Context, r ingestRepo) {
		for n, expected := range map[int]QualityReport{
			2: {Sampled: 2, MissingOverview: 1, ZeroCinovaScore: 1, MissingProviders: 1, MissingPlot: 1, MissingMoods: 1, PassRate: rate(5, 16)},
			9: {Sampled: 3, MissingOverview: 2, ZeroCinovaScore: 2, MissingProviders: 2, MissingPlot: 1, MissingSynopsis: 1, MissingEditorial: 1,
				MissingThemes: 1, MissingMoods: 2, PassRate: rate(12, 24)},
		} {
			got, err := r.SampleQuality(ctx, n)
			must(t, err)
			want(t, fmt.Sprint("sample of ", n), *got, expected)
		}

		films, err := r.AssessEnrichedMovies(ctx, 9)
		must(t, err)
		want(t, "films", *films, AssessmentReport{TotalEnriched: 2, Sampled: 2,
			MissingOverview: 1, ZeroCinovaScore: 1, MissingProviders: 1, MissingPlot: 1, MissingMoods: 1,
			EditorialTooShort: 1, EditorialTooLong: 1, SynopsisTooShort: 1,
			PassRatePhase1: rate(4, 9), PassRatePhase2: rate(1, 6), PassRateContent: rate(3, 4), PassRateOverall: rate(8, 19)})
		films, err = r.AssessEnrichedMovies(ctx, 1)
		must(t, err)
		want(t, "one film", []int{films.TotalEnriched, films.Sampled}, []int{2, 1})
		shows, err := r.AssessEnrichedTVShows(ctx, 9)
		must(t, err)
		want(t, "shows", *shows, AssessmentReport{TotalEnriched: 1, Sampled: 1, EditorialTooShort: 1, SynopsisTooShort: 1,
			PassRatePhase1: 1, PassRatePhase2: 1, PassRateContent: 0, PassRateOverall: rate(2, 9)})
	})
	forBoth(t, testData{}, func(t *testing.T, ctx context.Context, r ingestRepo) {
		sample, err := r.SampleQuality(ctx, 9)
		must(t, err)
		films, err := r.AssessEnrichedMovies(ctx, 9)
		must(t, err)
		want(t, "without titles", []any{*sample, *films}, []any{QualityReport{}, AssessmentReport{}})
	})
}

// scores returns the score of each title by its media type and number.
func scores(t *testing.T, r ingestRepo) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, line := range stored(t, r) {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var m models.Movie // a show has the same names for these three
		must(t, json.Unmarshal([]byte(line), &m))
		out[fmt.Sprint(m.MediaType, " ", m.TMDBID)] = m.CinovaScore
	}
	return out
}

func wantScores(t *testing.T, what string, got, expected map[string]float64) {
	t.Helper()
	want(t, what+": titles", len(got), len(expected))
	for title, score := range expected {
		if math.Abs(got[title]-score) > 0.001 {
			t.Errorf("%s: %s has %v, want %v", what, title, got[title], score)
		}
	}
}

func TestInfluenceOfDirectors(t *testing.T) {
	forBoth(t, testData{}, func(t *testing.T, ctx context.Context, r ingestRepo) {
		person := func(id int64, name string) models.Person { return models.Person{TMDBID: id, Name: name} }
		mann, refn, scott := person(70, "Mann"), person(71, "Refn"), person(72, "Scott")
		film := func(id int64, score float64, directors ...models.Person) *models.Movie {
			return &models.Movie{TMDBID: id, Title: "Film", CinovaScore: score, Directors: directors}
		}
		must(t, r.UpsertMovie(ctx, film(7, 60, refn)))
		must(t, r.UpsertMovie(ctx, film(8, 40, refn, scott, person(73, "Four"), person(74, "Five"))))
		must(t, r.UpsertMovie(ctx, film(9, 30, person(75, "Scott")))) // another one with the same name
		must(t, r.UpsertMovie(ctx, film(10, 85)))
		must(t, r.UpsertMovie(ctx, &models.Movie{TMDBID: 11, Title: "As an actor", CinovaScore: 20, Cast: []models.Person{mann}}))
		must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: 7, Name: "Show", CinovaScore: 50, Creators: []models.Person{mann}}))
		expected := map[string]float64{"movie 7": 60, "movie 8": 40, "movie 9": 30, "movie 10": 85, "movie 11": 20, "tv 7": 50}
		must(t, r.AddDirectorInfluence(ctx, 0.10))
		wantScores(t, "nobody influenced anybody", scores(t, r), expected)

		// Mann influenced two, Refn and Scott one. Kubrick influenced the most, but directed nothing here
		for _, pair := range [][2]string{{"Refn", "Mann"}, {"Scott", "Mann"}, {"Refn", "Mann"}, {"Safdie", "Refn"}, {"Safdie", "Scott"},
			{"Refn", "Kubrick"}, {"Scott", "Kubrick"}, {"Mann", "Kubrick"}} {
			must(t, r.UpsertInfluenceRelationship(ctx, pair[0], pair[1]))
		}
		must(t, r.AddDirectorInfluence(ctx, 0.10))
		must(t, r.AddDirectorInfluence(ctx, 0.10)) // nothing is added twice
		expected = map[string]float64{"movie 7": 65, "movie 8": 45, "movie 9": 35, "movie 10": 85, "movie 11": 20, "tv 7": 60}
		wantScores(t, "with influence", scores(t, r), expected)

		must(t, r.UpsertMovie(ctx, film(7, 62, refn)))
		must(t, r.UpsertTVShow(ctx, &models.TVShow{TMDBID: 7, Name: "Show", CinovaScore: 51, Creators: []models.Person{mann}}))
		expected["movie 7"], expected["tv 7"] = 67, 61
		wantScores(t, "loaded again", scores(t, r), expected)
		must(t, r.AddDirectorInfluence(ctx, 0.20))
		expected = map[string]float64{"movie 7": 72, "movie 8": 50, "movie 9": 40, "movie 10": 85, "movie 11": 20, "tv 7": 71}
		wantScores(t, "with another weight", scores(t, r), expected)

		if r, ok := r.(*PostgresRepository); ok {
			// Neo4j connects a person who comes after the influences only with the next full load, and never forgets a director
			must(t, r.UpsertInfluenceRelationship(ctx, "Refn\x00", "Kubrick\xff"))
			must(t, r.UpsertMovie(ctx, film(12, 70, person(76, "Kubrick"))))
			must(t, r.UpsertMovie(ctx, film(7, 62, person(74, "Five"))))
			must(t, r.AddDirectorInfluence(ctx, 0.30))
			expected = map[string]float64{"movie 7": 62, "movie 8": 50, "movie 9": 40, "movie 10": 85, "movie 11": 20, "movie 12": 100, "tv 7": 71}
			wantScores(t, "new people", scores(t, r), expected)
			want(t, "titles whose score is not the sum", lines(t, r, `SELECT title FROM titles WHERE cinova_score <> base_score + prestige_points`), []string{})
		}
	})
}

func TestSameScoresAsNeo4j(t *testing.T) {
	inPostgres, inNeo4j := postgresWith(t, testData{}), neo4jWith(t, testData{})
	ctx, rnd := context.Background(), rand.New(rand.NewSource(1))
	both := func(do func(r ingestRepo) error) {
		t.Helper()
		must(t, do(inPostgres))
		must(t, do(inNeo4j))
	}
	director := func() models.Person { // 80 people with 75 names
		n := rnd.Intn(80)
		return models.Person{TMDBID: int64(n + 1), Name: fmt.Sprint("Director ", n%75)}
	}
	films, shows := []models.Movie{}, []models.TVShow{}
	for i := range 200 {
		directors := []models.Person{}
		for range rnd.Intn(4) {
			directors = append(directors, director())
		}
		films = append(films, models.Movie{TMDBID: int64(i + 1), Title: "Film", CinovaScore: rnd.Float64() * 90, Directors: directors, Cast: []models.Person{director()}})
		if i < 100 {
			shows = append(shows, models.TVShow{TMDBID: int64(i + 1), Name: "Show", CinovaScore: rnd.Float64() * 90, Creators: []models.Person{director()}})
		}
	}
	load := func(films []models.Movie, shows []models.TVShow) {
		for _, m := range films {
			both(func(r ingestRepo) error { return r.UpsertMovie(ctx, &m) })
		}
		for _, s := range shows {
			both(func(r ingestRepo) error { return r.UpsertTVShow(ctx, &s) })
		}
	}
	name := func() string {
		if rnd.Intn(5) == 0 {
			return fmt.Sprint("Outsider ", rnd.Intn(20))
		}
		return fmt.Sprint("Director ", min(rnd.Intn(75), rnd.Intn(75))) // some influenced many
	}
	influences := func(n int) {
		for range n {
			of, by := name(), name()
			both(func(r ingestRepo) error { return r.UpsertInfluenceRelationship(ctx, of, by) })
		}
		both(func(r ingestRepo) error { return r.AddDirectorInfluence(ctx, 0.10) })
	}
	check := func(what string) {
		t.Helper()
		wantScores(t, what, scores(t, inPostgres), scores(t, inNeo4j))
	}
	load(films, shows)
	influences(200)
	check("300 titles")
	want(t, "titles", len(scores(t, inPostgres)), 300)
	if n := lines(t, inPostgres, `SELECT title FROM titles WHERE prestige_points > 0`); len(n) < 100 || len(n) > 290 {
		t.Errorf("%d titles have influence, the test needs both kinds", len(n))
	}
	for i := range films {
		films[i].CinovaScore++
	}
	load(films[:40], shows[:20])
	check("some of them loaded again")
	influences(60)
	check("more influences")
}
