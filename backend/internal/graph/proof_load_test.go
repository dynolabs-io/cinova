//go:build proof

package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// loadProofPostgres copies the data into the empty tables of r.
func loadProofPostgres(t *testing.T, r *PostgresRepository, d *proofData) {
	t.Helper()
	loadPostgres(t, r.pool, d.testData)
	influences, profiles := [][]any{}, [][]any{}
	for _, pair := range d.influences {
		influences = append(influences, []any{pair[1], pair[0]})
	}
	for user, p := range d.profiles {
		profiles = append(profiles, []any{user, p.Preset, p.Audience, p.Critic, p.Award, p.Prestige, p.Commercial})
	}
	ctx := context.Background()
	_, err := r.pool.CopyFrom(ctx, pgx.Identifier{"influences"}, []string{"influencer_name", "director_name"}, pgx.CopyFromRows(influences))
	must(t, err)
	_, err = r.pool.CopyFrom(ctx, pgx.Identifier{"scoring_profiles"},
		[]string{"user_id", "preset", "audience", "critic", "award", "prestige", "commercial"}, pgx.CopyFromRows(profiles))
	must(t, err)
	_, err = r.pool.Exec(ctx, `VACUUM (ANALYZE)`) // as after the real move
	must(t, err)
}

// loadProofNeo4j writes the same data into an empty Neo4j that has its indexes. Through the
// methods of the program, one transaction per person and genre, it would take most of an hour.
// TestProofLoader compares the result with theirs.
func loadProofNeo4j(ctx context.Context, r *MovieRepository, d *proofData) error {
	films, shows, all := d.titles()[:len(d.movies)], d.titles()[len(d.movies):], d.titles()
	var err error
	create := func(rowsPerTransaction int, rows iter.Seq[any], cypher string) {
		batch := []any{}
		flush := func() {
			if err == nil && len(batch) > 0 {
				err = r.driver.RunWriteUnit(ctx, "UNWIND $rows AS r "+cypher, map[string]any{"rows": batch})
			}
			batch = batch[:0]
		}
		for row := range rows {
			if batch = append(batch, row); len(batch) == rowsPerTransaction {
				flush()
			}
		}
		flush()
	}

	create(500, func(yield func(any) bool) {
		for _, m := range d.movies {
			props := map[string]any{
				"tmdb_id": m.TMDBID, "imdb_id": m.IMDbID, "wikidata_id": m.WikidataID, "title": m.Title, "original_title": m.OriginalTitle,
				"tagline": m.Tagline, "overview": m.Overview, "release_date": m.ReleaseDate, "runtime": m.Runtime, "vote_average": m.VoteAverage,
				"vote_count": m.VoteCount, "popularity": m.Popularity, "budget": m.Budget, "revenue": m.Revenue, "certification": m.Certification,
				"trailer_youtube_key": m.TrailerYouTubeKey, "poster_path": m.PosterPath, "backdrop_path": m.BackdropPath,
				"original_language": m.OriginalLanguage, "spoken_languages": m.SpokenLanguages, "collection_id": m.CollectionID,
				"collection_name": m.CollectionName, "adult": m.Adult, "base_score": m.CinovaScore, "cinova_score": m.CinovaScore,
				"imdb_score": optionalFloat(m.IMDbScore), "rt_score": optionalFloat(m.RTScore), "metacritic_score": optionalFloat(m.MetacriticScore),
				"plot_summary": m.PlotSummary, "cinova_synopsis": m.CinovaSynopsis, "cinova_editorial": m.CinovaEditorial,
			}
			if m.VerticalTrailerYouTubeKey != "" { // a film without a search for one does not have it
				props["vertical_trailer_youtube_key"] = m.VerticalTrailerYouTubeKey
			}
			if !yield(props) {
				return
			}
		}
	}, `CREATE (n:Movie) SET n = r`)
	create(500, func(yield func(any) bool) {
		for _, s := range d.shows {
			if !yield(map[string]any{
				"tmdb_id": s.TMDBID, "name": s.Name, "original_name": s.OriginalName, "wikidata_id": s.WikidataID, "tagline": s.Tagline,
				"overview": s.Overview, "first_air_date": s.FirstAirDate, "last_air_date": s.LastAirDate, "number_of_seasons": s.NumberOfSeasons,
				"number_of_episodes": s.NumberOfEpisodes, "vote_average": s.VoteAverage, "vote_count": s.VoteCount, "popularity": s.Popularity,
				"poster_path": s.PosterPath, "backdrop_path": s.BackdropPath, "original_language": s.OriginalLanguage, "status": s.Status,
				"base_score": s.CinovaScore, "cinova_score": s.CinovaScore, "plot_summary": s.PlotSummary, "trailer_youtube_key": s.TrailerYouTubeKey,
				"cinova_synopsis": s.CinovaSynopsis, "cinova_editorial": s.CinovaEditorial,
			}) {
				return
			}
		}
	}, `CREATE (n:TVShow) SET n = r`)

	// What several titles share, by its key. The last one wins, as with MERGE and SET
	shared := func(add func(set func(key any, row ...any))) iter.Seq[any] {
		rows, keys := map[any][]any{}, []any{}
		add(func(key any, row ...any) {
			if rows[key] == nil {
				keys = append(keys, key)
			}
			rows[key] = append([]any{key}, row...)
		})
		return func(yield func(any) bool) {
			for _, key := range keys {
				if !yield(rows[key]) {
					return
				}
			}
		}
	}
	type set = func(key any, row ...any)
	create(3000, shared(func(set set) {
		for _, x := range all {
			for _, g := range x.genres {
				set(g.ID, g.Name)
			}
		}
	}), `CREATE (:Genre {id: r[0], name: r[1]})`)
	create(3000, shared(func(set set) {
		for _, x := range all {
			for _, p := range slices.Concat(x.cast, x.directors) {
				set(p.TMDBID, p.Name, p.ProfilePath)
			}
		}
	}), `CREATE (:Person {tmdb_id: r[0], name: r[1], profile_path: r[2]})`)
	create(3000, shared(func(set set) {
		for _, x := range all {
			for _, p := range x.themes {
				set(p.Name, p.Score)
			}
		}
	}), `CREATE (:Theme {name: r[0], score: r[1]})`)
	create(3000, shared(func(set set) {
		for _, x := range all {
			for _, p := range x.moods {
				set(p.Name, p.Score)
			}
		}
	}), `CREATE (:Mood {name: r[0], score: r[1]})`)
	create(3000, shared(func(set set) {
		for _, m := range d.movies { // keywords of shows are not written
			for _, k := range m.Keywords {
				set(k.ID, k.Name)
			}
		}
	}), `CREATE (:Keyword {id: r[0], name: r[1]})`)
	create(3000, shared(func(set set) {
		for _, m := range d.movies {
			for _, a := range m.Awards {
				set(a.WikidataID, a.AwardName, a.CeremonyName, a.Year, a.Category)
			}
		}
	}), `CREATE (:Award {wikidata_id: r[0], award_name: r[1], ceremony_name: r[2], year: r[3], category: r[4]})`)
	create(3000, shared(func(set set) {
		for _, x := range all {
			for _, p := range x.providers {
				set(p.ProviderID, p.ProviderName, p.LogoPath, p.DisplayPriority)
			}
		}
	}), `CREATE (:Provider {provider_id: r[0], provider_name: r[1], logo_path: r[2], display_priority: r[3]})`)

	for _, kind := range []struct {
		label, number string
		titles        []proofTitle
	}{{"Movie", "movie_tmdb_id", films}, {"TVShow", "show_tmdb_id", shows}} {
		// links creates what one list of the titles says. Each row begins with the number of the title
		links := func(cypher string, rowsOf func(x proofTitle, add func(row ...any))) {
			create(3000, func(yield func(any) bool) {
				for _, x := range kind.titles {
					more := true
					rowsOf(x, func(row ...any) { more = more && yield(append([]any{x.id}, row...)) })
					if !more {
						return
					}
				}
			}, "MATCH (n:"+kind.label+" {tmdb_id: r[0]}) "+strings.ReplaceAll(cypher, "NUMBER", kind.number+": r[0]"))
		}
		links(`MATCH (x:Genre {id: r[1]}) CREATE (n)-[:IN_GENRE]->(x)`, func(x proofTitle, add func(...any)) {
			for _, g := range x.genres {
				add(g.ID)
			}
		})
		links(`MATCH (x:Theme {name: r[1]}) CREATE (n)-[:HAS_THEME]->(x)`, func(x proofTitle, add func(...any)) {
			for _, p := range x.themes {
				add(p.Name)
			}
		})
		links(`MATCH (x:Mood {name: r[1]}) CREATE (n)-[:HAS_MOOD]->(x)`, func(x proofTitle, add func(...any)) {
			for _, p := range x.moods {
				add(p.Name)
			}
		})
		links(`MATCH (x:Person {tmdb_id: r[1]}) CREATE (x)-[:ACTED_IN {NUMBER, character: r[2], order: r[3]}]->(n)`, func(x proofTitle, add func(...any)) {
			for _, p := range x.cast {
				add(p.TMDBID, p.Role, p.Order)
			}
		})
		links(`MATCH (x:Person {tmdb_id: r[1]}) CREATE (x)-[:DIRECTED {NUMBER, job: r[2]}]->(n)`, func(x proofTitle, add func(...any)) {
			for _, p := range x.directors {
				add(p.TMDBID, p.Job)
			}
		})
		links(`MATCH (x:Provider {provider_id: r[1]}) CREATE (n)-[:AVAILABLE_ON {country: r[2], type: r[3]}]->(x)`, func(x proofTitle, add func(...any)) {
			for _, p := range x.providers {
				add(p.ProviderID, p.Country, p.Type)
			}
		})
	}
	filmLinks := func(cypher string, rowsOf func(m models.Movie, add func(row ...any))) {
		create(3000, func(yield func(any) bool) {
			for _, m := range d.movies {
				more := true
				rowsOf(m, func(row ...any) { more = more && yield(append([]any{m.TMDBID}, row...)) })
				if !more {
					return
				}
			}
		}, "MATCH (n:Movie {tmdb_id: r[0]}) "+cypher)
	}
	filmLinks(`MATCH (x:Keyword {id: r[1]}) CREATE (n)-[:HAS_KEYWORD]->(x)`, func(m models.Movie, add func(...any)) {
		for _, k := range m.Keywords {
			add(k.ID)
		}
	})
	for _, kind := range []struct {
		name       string
		nomination bool
	}{{"HAS_WON", false}, {"HAS_NOMINATION", true}} {
		filmLinks(`MATCH (x:Award {wikidata_id: r[1]}) CREATE (n)-[:`+kind.name+` {wikidata_id: r[1], recipient_name: r[2], year: r[3]}]->(x)`,
			func(m models.Movie, add func(...any)) {
				for _, a := range m.Awards {
					if a.IsNomination == kind.nomination {
						add(a.WikidataID, a.RecipientName, a.Year)
					}
				}
			})
	}

	// People influence each other by name. Without an index each pair would read all people
	if len(d.influences) > 0 && err == nil {
		if err = r.driver.RunWriteUnit(ctx, `CREATE INDEX proof_names FOR (p:Person) ON (p.name)`, nil); err != nil {
			return err
		}
		if _, err = r.driver.RunQuery(ctx, `CALL db.awaitIndexes(60)`, nil); err != nil {
			return err
		}
		create(500, func(yield func(any) bool) {
			for _, pair := range d.influences {
				if !yield([]any{pair[0], pair[1]}) {
					return
				}
			}
		}, `MERGE (d:Person {name: r[0]}) MERGE (i:Person {name: r[1]}) MERGE (d)-[x:INFLUENCED_BY]->(i) SET x.source = 'wikidata'`)
		if err == nil {
			err = r.driver.RunWriteUnit(ctx, `DROP INDEX proof_names`, nil)
		}
	}
	if err != nil {
		return err
	}
	return loadUsersNeo4j(ctx, r, d)
}

func loadUsersNeo4j(ctx context.Context, r *MovieRepository, d *proofData) error {
	records := []models.UserRecord{}
	for user, p := range d.profiles {
		records = append(records, models.UserRecord{OwnerType: "User", OwnerID: user, Kind: "PROFILE", Props: map[string]any{
			"scoring_preset": p.Preset, "scoring_audience": p.Audience, "scoring_critic": p.Critic, "scoring_award": p.Award,
			"scoring_prestige": p.Prestige, "scoring_commercial": p.Commercial,
		}})
	}
	for _, a := range timed(d.actions) {
		props := map[string]any{timeProp[a.kind]: a.at.UTC().Format(time.RFC3339)}
		if a.kind == "RATED" {
			props["score"] = a.score
		}
		records = append(records, models.UserRecord{OwnerType: a.ownerType, OwnerID: a.ownerID, Kind: a.kind, MediaType: a.mediaType, TMDBID: a.tmdbID, Props: props})
	}
	for batch := range slices.Chunk(records, 10000) {
		if _, err := r.RestoreUserRecords(ctx, batch); err != nil {
			return err
		}
	}
	// Neo4j counts its indexes in the background, and it plans anew when they changed much. This
	// is its ANALYZE
	_, err := r.driver.RunQuery(ctx, `CALL db.prepareForReplanning(120)`, nil)
	return err
}

// loadedRows counts what is in both databases. The proof compares nothing before it is equal.
var loadedRows = []struct{ what, sql, cypher string }{
	{"films", `titles WHERE media_type = 'movie'`, `(n:Movie)`},
	{"shows", `titles WHERE media_type = 'tv'`, `(n:TVShow)`},
	{"people", `people`, `(n:Person) WHERE n.tmdb_id IS NOT NULL`},
	{"cast", `title_people WHERE role = 'cast'`, `()-[n:ACTED_IN]->()`},
	{"directors and creators", `title_people WHERE role <> 'cast'`, `()-[n:DIRECTED]->()`},
	{"genres of titles", `title_genres`, `()-[n:IN_GENRE]->()`},
	{"themes", `tags WHERE kind = 'theme'`, `(n:Theme)`},
	{"themes of titles", `title_tags JOIN tags ON id = tag_id AND kind = 'theme'`, `()-[n:HAS_THEME]->()`},
	{"moods of titles", `title_tags JOIN tags ON id = tag_id AND kind = 'mood'`, `()-[n:HAS_MOOD]->()`},
	{"providers of titles", `title_providers`, `()-[n:AVAILABLE_ON]->()`},
	{"wins", `title_awards WHERE NOT is_nomination`, `()-[n:HAS_WON]->()`},
	{"nominations", `title_awards WHERE is_nomination`, `()-[n:HAS_NOMINATION]->()`},
	{"influences", `influences`, `()-[n:INFLUENCED_BY]->()`},
	{"ratings", `user_titles WHERE kind = 'RATED'`, `()-[n:RATED]->()`},
	{"saves", `user_titles WHERE kind = 'SAVED'`, `()-[n:SAVED]->()`},
	{"dismissals", `user_titles WHERE kind = 'DISMISSED'`, `()-[n:DISMISSED]->()`},
	{"profiles", `scoring_profiles`, `(n:User) WHERE n.scoring_preset IS NOT NULL`},
}

func countLoaded(ctx context.Context, pg *PostgresRepository, neo *MovieRepository) (summary string, err error) {
	parts := []string{}
	for _, c := range loadedRows {
		var rows int64
		if err := pg.pool.QueryRow(ctx, `SELECT count(*) FROM `+c.sql).Scan(&rows); err != nil {
			return "", fmt.Errorf("count %s: %w", c.what, err)
		}
		records, err := neo.driver.RunQuery(ctx, `MATCH `+c.cypher+` RETURN count(n) AS n`, nil)
		if err != nil {
			return "", fmt.Errorf("count %s: %w", c.what, err)
		}
		if other := int64Val(records[0].AsMap()["n"]); rows != other {
			return "", fmt.Errorf("the databases do not hold the same: %d %s in PostgreSQL, %d in Neo4j", rows, c.what, other)
		}
		parts = append(parts, fmt.Sprintf("%d %s", rows, c.what))
	}
	return strings.Join(parts, ", "), nil
}

// machine says what the databases and the build host gave the run.
func machine(ctx context.Context, pg *PostgresRepository, neo *MovieRepository) string {
	var postgres string
	if err := pg.pool.QueryRow(ctx, `SELECT string_agg(name || '=' || setting || COALESCE(unit, ''), ' ' ORDER BY name) FROM pg_settings
		WHERE name IN ('server_version', 'shared_buffers', 'work_mem', 'jit', 'fsync', 'max_parallel_workers_per_gather')`).Scan(&postgres); err != nil {
		postgres = err.Error()
	}
	neo4j := ""
	records, err := neo.driver.RunQuery(ctx, `CALL dbms.components() YIELD versions, edition RETURN 'version' AS name, versions[0] + ' ' + edition AS value`, nil)
	if err != nil {
		neo4j = err.Error()
	}
	settings, err := neo.driver.RunQuery(ctx, `SHOW SETTINGS YIELD name, value WHERE name IN ['server.memory.heap.max_size', 'server.memory.pagecache.size'] RETURN name, value`, nil)
	if err != nil {
		neo4j += err.Error()
	}
	for _, rec := range append(records, settings...) {
		row := rec.AsMap()
		neo4j += strVal(row["name"]) + "=" + strVal(row["value"]) + " "
	}
	load, _ := os.ReadFile("/proc/loadavg")
	return fmt.Sprintf("PostgreSQL: %s\nNeo4j: %s\nload of the host (1, 5, 15 minutes): %s", postgres, neo4j, strings.TrimSpace(string(load)))
}

// graphLines is everything that is in Neo4j, one sorted line per node and relationship.
func graphLines(t *testing.T, r *MovieRepository, ctx context.Context) []string {
	t.Helper()
	out := []string{}
	for _, cypher := range []string{
		`MATCH (n) RETURN labels(n)[0] AS kind, '' AS a, '' AS b, properties(n) AS props`,
		`MATCH (a)-[r]->(b)
		 WITH r, [x IN [a, b] | labels(x)[0] + ' ' + coalesce(toString(x.tmdb_id), toString(x.id), toString(x.provider_id), x.wikidata_id, x.name)] AS ends
		 RETURN type(r) AS kind, ends[0] AS a, ends[1] AS b, properties(r) AS props`,
	} {
		records, err := r.driver.RunQuery(ctx, cypher, nil)
		must(t, err)
		for _, rec := range records {
			row := rec.AsMap()
			props := row["props"].(map[string]any)
			if props["vertical_trailer_youtube_key"] == "" {
				delete(props, "vertical_trailer_youtube_key")
			}
			text, err := json.Marshal(props)
			must(t, err)
			out = append(out, fmt.Sprint(row["kind"], " ", row["a"], " ", row["b"], " ", string(text)))
		}
	}
	slices.Sort(out)
	return out
}

// TestProofLoader shows that the fast loader writes what the methods of the program write.
func TestProofLoader(t *testing.T) {
	size := writingSize
	size.films, size.shows, size.sameNumber, size.actions, size.accounts, size.sessions = 40, 20, 10, 10, 10, 10
	size.reels = 10
	d := generate(size, 2)
	r := neo4jWith(t, d.testData)
	ctx := context.Background()
	for _, pair := range d.influences {
		must(t, r.UpsertInfluenceRelationship(ctx, pair[0], pair[1]))
	}
	for user, p := range d.profiles {
		must(t, r.UpsertScoringProfile(ctx, user, p))
	}
	program := graphLines(t, r, ctx)

	fast, ctx := emptyNeo4j(t)
	must(t, loadProofNeo4j(ctx, fast, d))
	loaded := graphLines(t, fast, ctx)
	if len(program) < 1000 {
		t.Errorf("only %d nodes and relationships", len(program))
	}
	differences := 0
	for i := range max(len(program), len(loaded)) {
		if i >= len(program) || i >= len(loaded) || program[i] != loaded[i] {
			differences++
			if differences <= 5 && i < len(program) && i < len(loaded) {
				t.Errorf("line %d\nthe program writes %s\nthe loader writes  %s", i, program[i], loaded[i])
			}
		}
	}
	want(t, "nodes and relationships", len(loaded), len(program))
	want(t, "differences", differences, 0)

	pg := postgresWith(t, testData{})
	loadProofPostgres(t, pg, d)
	summary, err := countLoaded(ctx, pg, fast)
	must(t, err)
	t.Log("in both databases: ", summary)
}
