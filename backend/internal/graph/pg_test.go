package graph

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

var (
	imdb, rt, metacritic = 8.3, 0.0, 76.0

	inUS   = models.Provider{ProviderID: 8, ProviderName: "Netflix", LogoPath: "/n.jpg", DisplayPriority: 1, Type: "flatrate", Country: "US"}
	rentUS = models.Provider{ProviderID: 2, ProviderName: "Apple TV+", LogoPath: "/a.jpg", DisplayPriority: 2, Type: "rent", Country: "US"}
	inTR   = models.Provider{ProviderID: 9, ProviderName: "BluTV", Type: "flatrate", Country: "TR"}

	fullMovie = models.Movie{
		TMDBID: 949, MediaType: "movie", IMDbID: "tt0113277", WikidataID: "Q42198", Title: "Heat", OriginalTitle: "Heat (original)",
		Tagline: "A Los Angeles crime saga", Overview: "A thief plans a last job.", ReleaseDate: "1995-12-15", Runtime: 170,
		VoteAverage: 7.9, VoteCount: 7000, Popularity: 60.5, Budget: 60000000, Revenue: 187436818, Certification: "R",
		TrailerYouTubeKey: "trailer", PosterPath: "/poster.jpg", BackdropPath: "/backdrop.jpg", OriginalLanguage: "en",
		SpokenLanguages: []string{"English", "Español"}, CollectionID: 5, CollectionName: "Heat Collection", Adult: true,
		CinovaScore: 85.25, IMDbScore: &imdb, RTScore: &rt, MetacriticScore: &metacritic,
		Genres:      []models.Genre{{ID: 80, Name: "Crime"}, {ID: 18, Name: "Drama"}},
		Keywords:    []models.Keyword{{ID: 1, Name: "bank \"job\""}},
		Themes:      []models.Theme{{Name: "Heist", Score: 0.9}},
		Moods:       []models.Mood{{Name: "tense", Score: 0.8}},
		Cast:        []models.Person{{TMDBID: 1158, Name: "Ál Pacino", ProfilePath: "/p.jpg", Role: "Hanna", Order: 1}},
		Directors:   []models.Person{{TMDBID: 638, Name: "Michael Mann", ProfilePath: "/m.jpg", Job: "Director"}},
		Providers:   []models.Provider{inUS, rentUS, inTR},
		Awards:      []models.Award{{WikidataID: "Q1", AwardName: "Best Film", CeremonyName: "Awards", Year: 1996, RecipientName: "Art Linson"}},
		PlotSummary: "plot", CinovaSynopsis: "synopsis", CinovaEditorial: "editorial", VerticalTrailerYouTubeKey: "vertical",
	}
	// The show has the number of the film
	fullShow = models.TVShow{
		TMDBID: 949, MediaType: "tv", WikidataID: "Q7", Name: "The Expanse", OriginalName: "Expanse (original)", Tagline: "Tagline",
		Overview: "A detective.", FirstAirDate: "2015-12-14", LastAirDate: "2022-01-14", NumberOfSeasons: 6, NumberOfEpisodes: 62,
		VoteAverage: 8.1, VoteCount: 3000, Popularity: 50.5, PosterPath: "/show.jpg", BackdropPath: "/show-backdrop.jpg",
		OriginalLanguage: "en", Status: "Ended", CinovaScore: 83.5, TrailerYouTubeKey: "show-trailer",
		PlotSummary: "show plot", CinovaSynopsis: "show synopsis", CinovaEditorial: "show editorial",
		Genres:    []models.Genre{{ID: 18, Name: "Drama"}},
		Keywords:  []models.Keyword{{ID: 2, Name: "space"}},
		Themes:    []models.Theme{{Name: "Heist", Score: 0.9}},
		Moods:     []models.Mood{{Name: "epic", Score: 0.7}},
		Cast:      []models.Person{{TMDBID: 1158, Name: "Ál Pacino", ProfilePath: "/p.jpg", Role: "Himself", Order: 2}},
		Creators:  []models.Person{{TMDBID: 11, Name: "Mark Fergus", ProfilePath: "/f.jpg"}},
		Providers: []models.Provider{inUS},
	}
	// Titles whose lists are all nil
	bareMovie = models.Movie{TMDBID: 1, MediaType: "movie", Title: "Ronin", VerticalTrailerYouTubeKey: "NOT_FOUND"}
	bareShow  = models.TVShow{TMDBID: 1, MediaType: "tv", Name: "Undated"}
)

// unset returns the names of the fields that have no value.
func unset(title any) []string {
	v, out := reflect.ValueOf(title), []string{}
	for i := range v.NumField() {
		if v.Field(i).IsZero() {
			out = append(out, v.Type().Field(i).Name)
		}
	}
	return out
}

// lines returns the rows of a query with one text column.
func lines(t *testing.T, r *PostgresRepository, sql string) []string {
	t.Helper()
	rows, err := r.pool.Query(context.Background(), sql)
	must(t, err)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	must(t, err)
	return out
}

func TestEveryFieldOfATitleInPostgres(t *testing.T) {
	want(t, "fields of the film without a value", unset(fullMovie), []string{"Writers", "Producers"})
	want(t, "fields of the show without a value", unset(fullShow), []string{})
	r := postgresWith(t, testData{movies: []models.Movie{fullMovie, bareMovie}, shows: []models.TVShow{fullShow, bareShow}})
	ctx := context.Background()

	movie := func(id int64) (m models.Movie) {
		must(t, r.pool.QueryRow(ctx, pageColumns+`, t.keywords FROM titles t WHERE t.media_type = 'movie' AND t.tmdb_id = $2`, "US", id).
			Scan(append(pageFields(&m), &m.Keywords)...))
		return m
	}
	show := func(id int64) (s models.TVShow) {
		must(t, r.pool.QueryRow(ctx, `SELECT `+showColumns+`, t.keywords, `+titleGenres+`, `+titleProviders+`
			FROM titles t WHERE t.media_type = 'tv' AND t.tmdb_id = $2`, "US", id).
			Scan(append(showFields(&s), &s.Keywords, &s.Genres, &s.Providers)...))
		return s
	}
	shown := func(p models.Provider) models.Provider {
		p.Country, p.DisplayPriority = "", 0
		return p
	}
	// What is in the other tables is compared below
	wantMovie, wantShow := fullMovie, fullShow
	wantMovie.Themes, wantMovie.Moods, wantMovie.Cast, wantMovie.Directors, wantMovie.Awards = nil, nil, nil, nil, nil
	wantMovie.Providers = []models.Provider{shown(inUS), shown(rentUS)}
	wantShow.Themes, wantShow.Moods, wantShow.Cast, wantShow.Creators = nil, nil, nil, nil
	wantShow.Providers = []models.Provider{shown(inUS)}
	want(t, "film", movie(949), wantMovie)
	want(t, "show", show(949), wantShow)

	bare := bareMovie
	bare.VerticalTrailerYouTubeKey, bare.SpokenLanguages, bare.Keywords = "", []string{}, []models.Keyword{}
	want(t, "film without lists", movie(1), bare)
	bareTV := bareShow
	bareTV.Keywords = []models.Keyword{}
	want(t, "show without lists", show(1), bareTV)

	for _, tc := range []struct {
		sql  string
		want []string
	}{
		{`SELECT concat_ws('|', media_type, base_score, prestige_points, cinova_score) FROM titles WHERE tmdb_id = 949 ORDER BY 1`,
			[]string{"movie|85.25|0|85.25", "tv|83.5|0|83.5"}},
		{`SELECT concat_ws('|', media_type, title_fold, topic_text) FROM title_search WHERE tmdb_id = 949 ORDER BY 1`,
			[]string{"movie|heat|" + titleTopicText("Heat", "A thief plans a last job."), "tv|the expanse|" + titleTopicText("The Expanse", "A detective.")}},
		{`SELECT concat_ws('|', id, name, name_lower) FROM genres ORDER BY id`,
			[]string{"18|Drama|drama", "80|Crime|crime"}},
		{`SELECT concat_ws('|', x.media_type, x.tmdb_id, g.kind, g.name, g.name_lower, g.topic_text, x.score)
		  FROM title_tags x JOIN tags g ON g.id = x.tag_id ORDER BY 1`,
			[]string{"movie|949|mood|tense|tense|" + topicText("tense") + "|0.8", "movie|949|theme|Heist|heist|" + topicText("Heist") + "|0.9",
				"tv|949|mood|epic|epic|" + topicText("epic") + "|0.7", "tv|949|theme|Heist|heist|" + topicText("Heist") + "|0.9"}},
		{`SELECT concat_ws('|', x.media_type, x.tmdb_id, x.role, p.tmdb_id, p.name, p.name_fold, p.profile_path, x.character, x.billing)
		  FROM title_people x JOIN people p ON p.tmdb_id = x.person_id ORDER BY 1`,
			[]string{"movie|949|cast|1158|Ál Pacino|al pacino|/p.jpg|Hanna|1", "movie|949|director|638|Michael Mann|michael mann|/m.jpg||0",
				"tv|949|cast|1158|Ál Pacino|al pacino|/p.jpg|Himself|2", "tv|949|creator|11|Mark Fergus|mark fergus|/f.jpg||0"}},
		{`SELECT concat_ws('|', x.media_type, x.tmdb_id, a.wikidata_id, a.award_name, a.ceremony_name, x.is_nomination, x.year, x.recipient_name)
		  FROM title_awards x JOIN awards a ON a.wikidata_id = x.award_id`,
			[]string{"movie|949|Q1|Best Film|Awards|f|1996|Art Linson"}},
		{`SELECT concat_ws('|', provider_id, name_lower, name_key) FROM providers ORDER BY provider_id`,
			[]string{"2|apple tv+|appletv", "8|netflix|netflix", "9|blutv|blutv"}},
	} {
		want(t, tc.sql, lines(t, r, tc.sql), tc.want)
	}
}

func TestEveryFieldOfATitleInNeo4j(t *testing.T) {
	r := neo4jWith(t, testData{movies: []models.Movie{fullMovie, bareMovie}, shows: []models.TVShow{fullShow, bareShow}})
	ctx := context.Background()
	m, err := r.GetMovie(ctx, 949)
	must(t, err)
	slices.SortFunc(m.Genres, func(a, b models.Genre) int { return strings.Compare(a.Name, b.Name) })
	wantMovie := fullMovie
	wantMovie.Providers = nil // not part of GetMovie
	want(t, "film", *m, wantMovie)
	s, err := r.GetTVShow(ctx, 949)
	must(t, err)
	wantShow := fullShow
	wantShow.Providers = nil
	wantShow.Creators, wantShow.Keywords = []models.Person{}, []models.Keyword{} // Neo4j does not return them
	want(t, "show", *s, wantShow)
	providers, err := r.GetStreamingProviders(ctx, 949, "movie", "US")
	must(t, err)
	want(t, "providers", len(providers), 2)
}

func TestForBothLoadsTheSameActions(t *testing.T) {
	d := testData{
		movies: []models.Movie{fullMovie}, shows: []models.TVShow{fullShow}, users: []string{"idle"}, sessions: []string{"new phone"},
		actions: []userAction{
			{ownerType: "User", ownerID: "ann", kind: "RATED", mediaType: "movie", tmdbID: 949, score: -1},
			{ownerType: "User", ownerID: "ann", kind: "SAVED", mediaType: "tv", tmdbID: 949, at: testsBegan},
			{ownerType: "Session", ownerID: "phone", kind: "DISMISSED", mediaType: "movie", tmdbID: 949},
		},
	}
	at := func(seconds int) string { return fmt.Sprint(testsBegan.Unix() + int64(seconds)) }
	forBoth(t, d, func(t *testing.T, ctx context.Context, r any) {
		got := []string{}
		switch r := r.(type) {
		case *PostgresRepository:
			got = lines(t, r, `SELECT concat_ws(' ', owner_id, kind, media_type, tmdb_id, score, extract(epoch FROM acted_at)::bigint) FROM user_titles ORDER BY 1`)
			want(t, "owners", lines(t, r, `SELECT id FROM users UNION ALL SELECT uuid FROM anonymous_sessions ORDER BY 1`),
				[]string{"ann", "idle", "new phone", "phone"})
		case *MovieRepository:
			records, err := r.driver.RunQuery(ctx, `
				MATCH (o)-[rel:RATED|SAVED|DISMISSED]->(n)
				RETURN o.id + ' ' + type(rel) + ' ' + CASE WHEN n:Movie THEN 'movie ' ELSE 'tv ' END + n.tmdb_id
				       + coalesce(' ' + toString(toInteger(rel.score)), '') + ' '
				       + datetime(coalesce(rel.updated_at, rel.saved_at, rel.dismissed_at)).epochSeconds AS line
				ORDER BY line`, nil)
			must(t, err)
			for _, rec := range records {
				got = append(got, strVal(rec.AsMap()["line"]))
			}
		}
		want(t, "actions", got, []string{"ann RATED movie 949 -1 " + at(-3), "ann SAVED tv 949 " + at(0), "phone DISMISSED movie 949 " + at(-1)})
	})
}

func TestListQuery(t *testing.T) {
	film := func(id int64, title, released string, score float64, providers ...models.Provider) models.Movie {
		return models.Movie{TMDBID: id, Title: title, ReleaseDate: released, CinovaScore: score, Providers: providers, Genres: fullMovie.Genres}
	}
	r := postgresWith(t, testData{movies: []models.Movie{
		film(1, "Old", "1980-01-01", 90, inUS), film(2, "Undated counts as 2000", "", 80, rentUS, inUS), film(3, "New", "2026-01-01", 60, inUS, inTR),
		film(4, "Nowhere", "2026-01-01", 100, inTR), film(5, "Fourth", "1950-01-01", 90, inUS),
		film(6, "Wrong date", "9999-12-31", 0, inUS), film(7, "Oldest", "0000-00-00", 90, inUS),
	}})
	list := func(country string) []models.Movie {
		movies, err := r.queryMovies(context.Background(), `
			WITH page AS (
			    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY `+agedScore+` DESC, t.tmdb_id) AS place
			    FROM titles t WHERE `+available+` ORDER BY place LIMIT $2
			)`+pageTail, country, 3)
		must(t, err)
		return movies
	}
	got := list("US")
	want(t, "titles", titles(got), []string{"New", "Undated counts as 2000", "Old"})
	for i, providers := range []int{1, 2, 1} {
		want(t, "providers in the country", len(got[i].Providers), providers)
		want(t, "genres", got[i].Genres, fullMovie.Genres)
	}
	want(t, "no titles", list("FR"), []models.Movie{})
}

func TestCatalogSchemaCanRunAgain(t *testing.T) {
	r := postgresWith(t, testData{movies: []models.Movie{fullMovie}})
	_, err := r.pool.Exec(context.Background(), store.CatalogSchema)
	must(t, err)
	want(t, "titles", lines(t, r, `SELECT title FROM titles`), []string{"Heat"})
	want(t, "a new tag", lines(t, r, `INSERT INTO tags (kind, name, name_lower, topic_text) VALUES ('mood', 'x', 'x', 'x') RETURNING name`), []string{"x"})
	want(t, "jit", lines(t, r, `SHOW jit`), []string{"off"})
}

func TestMediaTypes(t *testing.T) {
	for mediaType, ok := range map[string]bool{"movie": true, "tv": true, "": false, "tvshow": false, "Movie": false} {
		want(t, mediaType, checkMediaType(mediaType) == nil, ok)
	}
}
