package graph

import (
	"context"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// How a part tests its methods in both databases:
//
//	type listRepo interface{ GetTrending(context.Context, string, int) ([]models.Movie, error) }
//	var _, _ listRepo = (*PostgresRepository)(nil), (*MovieRepository)(nil)
//
//	forBoth(t, testData{movies: films}, func(t *testing.T, ctx context.Context, r listRepo) { ... })
//
// postgresWith(t, data) and neo4jWith(t, data) give one of them, with r.pool or r.driver.

// testData is what a database holds when a test begins. The titles come with their genres,
// people, themes, moods, providers and awards. Neo4j has one score per theme and mood, not one
// per title, so a name needs the same score everywhere.
type testData struct {
	movies          []models.Movie
	shows           []models.TVShow
	actions         []userAction
	users, sessions []string // IDs of those without an action; the others are there anyway
}

// userAction is what an account or an anonymous session did with a title.
type userAction struct {
	ownerType, ownerID string // ownerType is "User" or "Session"
	kind               string // "RATED", "SAVED" or "DISMISSED"
	mediaType          string
	tmdbID             int64
	score              float64   // of a rating
	at                 time.Time // in whole seconds; without it, the first of the list is the oldest
}

var testsBegan = time.Now().UTC().Truncate(time.Second)

// timed gives each action without a time a second of its own before the tests began.
func timed(actions []userAction) []userAction {
	out := slices.Clone(actions)
	for i := range out {
		if out[i].at.IsZero() {
			out[i].at = testsBegan.Add(time.Duration(i-len(out)) * time.Second)
		}
	}
	return out
}

// forBoth runs a test in each database that is configured. R is the interface of a part.
func forBoth[R any](t *testing.T, d testData, test func(t *testing.T, ctx context.Context, r R)) {
	t.Run("PostgreSQL", func(t *testing.T) { test(t, context.Background(), any(postgresWith(t, d)).(R)) })
	t.Run("Neo4j", func(t *testing.T) { test(t, context.Background(), any(neo4jWith(t, d)).(R)) })
}

// postgresWith fills a schema of its own in the database with the URL TEST_DATABASE_URL, so the
// tests of other packages can use that database too. The tests are skipped without it.
func postgresWith(t *testing.T, d testData) *PostgresRepository {
	t.Helper()
	address := os.Getenv("TEST_DATABASE_URL")
	if address == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, address)
	must(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	schema := "graph_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = conn.Exec(ctx, `CREATE SCHEMA `+schema)
	must(t, err)
	t.Cleanup(func() {
		_, err := conn.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		must(t, err)
	})

	u, err := url.Parse(address)
	must(t, err)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	s, err := store.NewPostgresStore(ctx, u.String())
	must(t, err)
	t.Cleanup(s.Close)
	_, err = s.Pool().Exec(ctx, store.CatalogSchema)
	must(t, err)
	loadPostgres(t, s.Pool(), d)
	return NewPostgresRepository(s.Pool())
}

// loadPostgres copies the data into empty tables.
func loadPostgres(t *testing.T, pool *pgxpool.Pool, d testData) {
	t.Helper()
	rows := map[string][][]any{}
	add := func(table string, values ...any) { rows[table] = append(rows[table], values) }

	// Rows that several titles share, by their first column. The last one wins, as in Neo4j.
	shared := map[string]map[any][]any{}
	share := func(table string, key any, values ...any) {
		if shared[table] == nil {
			shared[table] = map[any][]any{}
		}
		shared[table][key] = append([]any{key}, values...)
	}
	tagIDs := map[[2]string]int{}

	addTitle := func(mediaType string, m models.Movie, creators []models.Person, lastAirDate, status string, seasons, episodes int) {
		add("titles", mediaType, m.TMDBID, m.Title, m.ReleaseDate, m.WikidataID, m.OriginalTitle, m.Tagline, m.Overview,
			m.PosterPath, m.BackdropPath, m.OriginalLanguage, m.TrailerYouTubeKey, m.VoteAverage, m.VoteCount, m.Popularity,
			orEmpty(m.Keywords), m.PlotSummary, m.CinovaSynopsis, m.CinovaEditorial, m.CinovaScore, m.CinovaScore,
			m.IMDbID, m.Certification, m.Adult, m.Runtime, m.Budget, m.Revenue, orEmpty(m.SpokenLanguages),
			m.CollectionID, m.CollectionName, m.IMDbScore, m.RTScore, m.MetacriticScore, m.VerticalTrailerYouTubeKey,
			lastAirDate, status, seasons, episodes)
		add("title_search", mediaType, m.TMDBID, fold(m.Title), titleTopicText(m.Title, m.Overview))
		for _, g := range m.Genres {
			share("genres", g.ID, g.Name, strings.ToLower(g.Name))
			add("title_genres", mediaType, m.TMDBID, g.ID)
		}
		addTag := func(kind, name string, score float64) {
			key := [2]string{kind, name}
			if tagIDs[key] == 0 {
				tagIDs[key] = len(tagIDs) + 1
				add("tags", tagIDs[key], kind, name, strings.ToLower(name), topicText(name))
			}
			add("title_tags", mediaType, m.TMDBID, tagIDs[key], score)
		}
		for _, x := range m.Themes {
			addTag("theme", x.Name, x.Score)
		}
		for _, x := range m.Moods {
			addTag("mood", x.Name, x.Score)
		}
		for role, people := range map[string][]models.Person{"cast": m.Cast, "director": m.Directors, "creator": creators} {
			for _, p := range people {
				share("people", p.TMDBID, p.Name, p.ProfilePath, fold(p.Name))
				add("title_people", mediaType, m.TMDBID, role, p.TMDBID, p.Role, p.Order)
			}
		}
		for _, a := range m.Awards {
			share("awards", a.WikidataID, a.AwardName, a.CeremonyName)
			add("title_awards", mediaType, m.TMDBID, a.WikidataID, a.IsNomination, a.Year, a.RecipientName)
		}
		for _, p := range m.Providers {
			share("providers", p.ProviderID, p.ProviderName, p.LogoPath, p.DisplayPriority, strings.ToLower(p.ProviderName), providerKey(p.ProviderName))
			add("title_providers", mediaType, m.TMDBID, p.Country, p.ProviderID, p.Type)
		}
	}
	for _, m := range d.movies {
		addTitle("movie", m, nil, "", "", 0, 0)
	}
	for _, s := range d.shows {
		addTitle("tv", models.Movie{
			TMDBID: s.TMDBID, Title: s.Name, ReleaseDate: s.FirstAirDate, WikidataID: s.WikidataID, OriginalTitle: s.OriginalName,
			Tagline: s.Tagline, Overview: s.Overview, PosterPath: s.PosterPath, BackdropPath: s.BackdropPath,
			OriginalLanguage: s.OriginalLanguage, TrailerYouTubeKey: s.TrailerYouTubeKey,
			VoteAverage: s.VoteAverage, VoteCount: s.VoteCount, Popularity: s.Popularity, CinovaScore: s.CinovaScore,
			PlotSummary: s.PlotSummary, CinovaSynopsis: s.CinovaSynopsis, CinovaEditorial: s.CinovaEditorial,
			Genres: s.Genres, Keywords: s.Keywords, Themes: s.Themes, Moods: s.Moods, Cast: s.Cast, Providers: s.Providers,
		}, s.Creators, s.LastAirDate, s.Status, s.NumberOfSeasons, s.NumberOfEpisodes)
	}

	for _, id := range d.users {
		share("users", id, id+"@example.com", "")
	}
	for _, id := range d.sessions {
		share("anonymous_sessions", id)
	}
	for _, a := range timed(d.actions) {
		if a.ownerType == "User" {
			share("users", a.ownerID, a.ownerID+"@example.com", "")
		} else {
			share("anonymous_sessions", a.ownerID)
		}
		var score any
		if a.kind == "RATED" {
			score = a.score
		}
		add("user_titles", a.ownerID, a.kind, a.mediaType, a.tmdbID, score, a.at)
	}
	for table, byKey := range shared {
		for _, row := range byKey {
			add(table, row...)
		}
	}

	ctx := context.Background()
	for _, c := range []struct{ table, columns string }{
		{"titles", `media_type tmdb_id title released wikidata_id original_title tagline overview
			poster_path backdrop_path original_language trailer_youtube_key vote_average vote_count popularity
			keywords plot_summary cinova_synopsis cinova_editorial base_score cinova_score
			imdb_id certification adult runtime budget revenue spoken_languages
			collection_id collection_name imdb_score rt_score metacritic_score vertical_trailer_youtube_key
			last_air_date status number_of_seasons number_of_episodes`},
		{"title_search", "media_type tmdb_id title_fold topic_text"},
		{"genres", "id name name_lower"},
		{"title_genres", "media_type tmdb_id genre_id"},
		{"tags", "id kind name name_lower topic_text"},
		{"title_tags", "media_type tmdb_id tag_id score"},
		{"people", "tmdb_id name profile_path name_fold"},
		{"title_people", "media_type tmdb_id role person_id character billing"},
		{"awards", "wikidata_id award_name ceremony_name"},
		{"title_awards", "media_type tmdb_id award_id is_nomination year recipient_name"},
		{"providers", "provider_id name logo_path display_priority name_lower name_key"},
		{"title_providers", "media_type tmdb_id country provider_id type"},
		{"users", "id email password_hash"},
		{"anonymous_sessions", "uuid"},
		{"user_titles", "owner_id kind media_type tmdb_id score acted_at"},
	} {
		_, err := pool.CopyFrom(ctx, pgx.Identifier{c.table}, strings.Fields(c.columns), pgx.CopyFromRows(rows[c.table]))
		must(t, err)
	}
	// COPY does not count the IDs of the tags. The next one that a test writes must be new
	_, err := pool.Exec(ctx, `SELECT setval(pg_get_serial_sequence('tags', 'id'), count(*) + 1) FROM tags`)
	must(t, err)
}

// neo4jWith fills the empty Neo4j through the methods of the program.
func neo4jWith(t *testing.T, d testData) *MovieRepository {
	t.Helper()
	r, ctx := emptyNeo4j(t)
	addTags := func(mediaType string, id int64, themes []models.Theme, moods []models.Mood) {
		for _, x := range themes {
			must(t, r.UpsertTheme(ctx, int(id), x.Name, x.Score, mediaType))
		}
		for _, x := range moods {
			must(t, r.UpsertMood(ctx, int(id), x.Name, x.Score, mediaType))
		}
	}
	for _, m := range d.movies {
		must(t, r.UpsertMovie(ctx, &m))
		addTags("movie", m.TMDBID, m.Themes, m.Moods)
		for _, a := range m.Awards {
			must(t, r.UpsertMovieAward(ctx, m.TMDBID, a))
		}
		must(t, r.SetVerticalTrailerKey(ctx, int(m.TMDBID), m.VerticalTrailerYouTubeKey))
	}
	for _, s := range d.shows {
		must(t, r.UpsertTVShow(ctx, &s))
		addTags("tv", s.TMDBID, s.Themes, s.Moods)
	}
	records := []models.UserRecord{}
	for _, a := range timed(d.actions) {
		props := map[string]any{timeProp[a.kind]: a.at.UTC().Format(time.RFC3339)}
		if a.kind == "RATED" {
			props["score"] = a.score
		}
		records = append(records, models.UserRecord{
			OwnerType: a.ownerType, OwnerID: a.ownerID, Kind: a.kind, MediaType: a.mediaType, TMDBID: a.tmdbID, Props: props,
		})
	}
	_, err := r.RestoreUserRecords(ctx, records)
	must(t, err)
	return r
}
