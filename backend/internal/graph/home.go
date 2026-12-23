package graph

import (
	"context"
	"fmt"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// ageDecayedScore ranks film m by quality with the age bias used across Discover
// and Home (lambda = 0.15 per year). Films without a usable release date count as 2000.
const ageDecayedScore = `m.cinova_score * exp(-0.15 * toFloat(date().year - coalesce(toInteger(substring(m.release_date, 0, 4)), 2000)))`

// homeMovieReturn completes a home row query that ends in "WITH m, rank, detail".
// detail is whatever the row needs to write its reason.
const homeMovieReturn = `
		ORDER BY rank DESC, m.tmdb_id
		LIMIT $limit
		OPTIONAL MATCH (m)-[:IN_GENRE]->(g:Genre)
		OPTIONAL MATCH (m)-[avail:AVAILABLE_ON {country: $country}]->(prov:Provider)
		RETURN m, rank, detail,
		       collect(DISTINCT {id: g.id, name: g.name})              AS genres,
		       collect(DISTINCT {provider_id: prov.provider_id,
		                          provider_name: prov.provider_name,
		                          logo_path: prov.logo_path,
		                          type: avail.type})                    AS providers
		ORDER BY rank DESC, m.tmdb_id
`

// HomeSeed is a film the user liked or saved, used to find similar ones.
type HomeSeed struct {
	TMDBID int64
	Title  string
	Rated  bool // false when it was only saved
}

// SimilarMovie is a film with the themes (or, without any, genres) it shares with a seed.
type SimilarMovie struct {
	models.Movie
	Shared []string
}

// AwardedMovie is a film with the names of the awards it won.
type AwardedMovie struct {
	models.Movie
	Awards []string
}

// discoverConditions returns the Cypher conditions for a Discover filter and adds
// their values to params. Values never go into the query text.
func discoverConditions(f models.DiscoverFilter, params map[string]interface{}) []string {
	var conds []string
	add := func(name, value, cond string) {
		if value != "" {
			params[name] = value
			conds = append(conds, cond)
		}
	}
	add("genre", f.Genre, "EXISTS { MATCH (m)-[:IN_GENRE]->(fg:Genre) WHERE toLower(fg.name) = toLower($genre) }")
	add("theme", f.Theme, "EXISTS { MATCH (m)-[:HAS_THEME]->(ft:Theme) WHERE toLower(ft.name) = toLower($theme) }")
	add("mood", f.Mood, "EXISTS { MATCH (m)-[:HAS_MOOD]->(fm:Mood) WHERE toLower(fm.name) = toLower($mood) }")
	add("provider", f.Provider, "EXISTS { MATCH (m)-[:AVAILABLE_ON {country: $country}]->(fp:Provider) WHERE toLower(fp.provider_name) = toLower($provider) }")
	return conds
}

// GetNewReleases returns films released between since and until (YYYY-MM-DD, inclusive), newest first.
func (r *MovieRepository) GetNewReleases(ctx context.Context, country, since, until string, limit int) ([]models.Movie, error) {
	records, err := r.driver.RunQuery(ctx, `
		MATCH (m:Movie)
		WHERE m.release_date >= $since AND m.release_date <= $until
		  AND m.poster_path IS NOT NULL AND m.poster_path <> ''
		WITH m, m.release_date AS rank, null AS detail`+homeMovieReturn,
		map[string]interface{}{"country": country, "since": since, "until": until, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("GetNewReleases query: %w", err)
	}
	return moviesFromRecords(records), nil
}

// GetAwardedMovies returns films that won awards, best first with the usual age bias.
func (r *MovieRepository) GetAwardedMovies(ctx context.Context, country string, limit int) ([]AwardedMovie, error) {
	records, err := r.driver.RunQuery(ctx, `
		MATCH (m:Movie)-[:HAS_WON]->(a:Award)
		WHERE m.poster_path IS NOT NULL AND m.poster_path <> ''
		  AND EXISTS { MATCH (m)-[:AVAILABLE_ON {country: $country}]->(:Provider) }
		WITH m, collect(DISTINCT a.award_name) AS detail
		WITH m, `+ageDecayedScore+` AS rank, detail`+homeMovieReturn,
		map[string]interface{}{"country": country, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("GetAwardedMovies query: %w", err)
	}
	movies := moviesFromRecords(records)
	out := make([]AwardedMovie, len(movies))
	for i, m := range movies {
		out[i] = AwardedMovie{Movie: m, Awards: stringList(records[i], "detail")}
	}
	return out, nil
}

// GetHomeSeeds returns the films a user most recently liked or saved.
func (r *MovieRepository) GetHomeSeeds(ctx context.Context, userID string, limit int) ([]HomeSeed, error) {
	records, err := r.driver.RunQuery(ctx, `
		MATCH (:User {id: $uid})-[rel:RATED|SAVED]->(m:Movie)
		WHERE type(rel) = 'SAVED' OR rel.score = 1.0
		WITH m, max(coalesce(rel.updated_at, rel.saved_at)) AS at,
		     max(CASE type(rel) WHEN 'RATED' THEN 1 ELSE 0 END) AS rated
		RETURN m.tmdb_id AS tmdb_id, m.title AS title, rated
		ORDER BY at DESC
		LIMIT $limit
	`, map[string]interface{}{"uid": userID, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("GetHomeSeeds query: %w", err)
	}
	seeds := make([]HomeSeed, 0, len(records))
	for _, rec := range records {
		id, _ := rec.Get("tmdb_id")
		title, _ := rec.Get("title")
		rated, _ := rec.Get("rated")
		seeds = append(seeds, HomeSeed{TMDBID: int64Val(id), Title: strVal(title), Rated: int64Val(rated) == 1})
	}
	return seeds, nil
}

// GetSimilarMovies returns films that share themes, moods and genres with a seed film.
// Films the user already rated, saved or dismissed are left out.
func (r *MovieRepository) GetSimilarMovies(ctx context.Context, seedID int64, userID, country string, limit int) ([]SimilarMovie, error) {
	records, err := r.driver.RunQuery(ctx, `
		MATCH (:Movie {tmdb_id: $seed})-[:HAS_THEME|HAS_MOOD|IN_GENRE]->(x)<-[:HAS_THEME|HAS_MOOD|IN_GENRE]-(m:Movie)
		WHERE m.tmdb_id <> $seed
		WITH m, count(DISTINCT x) AS overlap,
		     collect(DISTINCT CASE WHEN x:Theme THEN x.name END) AS themes,
		     collect(DISTINCT CASE WHEN x:Genre THEN x.name END) AS genre_names
		WHERE m.poster_path IS NOT NULL AND m.poster_path <> ''
		  AND EXISTS { MATCH (m)-[:AVAILABLE_ON {country: $country}]->(:Provider) }
		  AND NOT EXISTS { MATCH (:User {id: $uid})-[:RATED|SAVED|DISMISSED]->(m) }
		WITH m, overlap * `+ageDecayedScore+` AS rank,
		     CASE WHEN size(themes) > 0 THEN themes ELSE genre_names END AS detail`+homeMovieReturn,
		map[string]interface{}{"seed": seedID, "uid": userID, "country": country, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("GetSimilarMovies query: %w", err)
	}
	movies := moviesFromRecords(records)
	out := make([]SimilarMovie, len(movies))
	for i, m := range movies {
		out[i] = SimilarMovie{Movie: m, Shared: stringList(records[i], "detail")}
	}
	return out, nil
}

// GetTopNames returns the most common names on a taste dimension: "provider",
// "theme" or "mood". With a user ID it counts only films that user liked or
// saved. Without one it counts all films available in the country.
func (r *MovieRepository) GetTopNames(ctx context.Context, dimension, userID, country string, limit int) ([]string, error) {
	pattern, ok := map[string]string{
		"provider": "(m)-[:AVAILABLE_ON {country: $country, type: 'flatrate'}]->(n:Provider)",
		"theme":    "(m)-[:HAS_THEME]->(n:Theme)",
		"mood":     "(m)-[:HAS_MOOD]->(n:Mood)",
	}[dimension]
	if !ok {
		return nil, fmt.Errorf("GetTopNames: unknown dimension %q", dimension)
	}
	name := "n.name"
	if dimension == "provider" {
		name = "n.provider_name"
	}
	source := "MATCH (m:Movie) WHERE m.cinova_score > 50 AND EXISTS { MATCH (m)-[:AVAILABLE_ON {country: $country}]->(:Provider) }"
	if userID != "" {
		source = "MATCH (:User {id: $uid})-[rel:RATED|SAVED]->(m:Movie) WHERE type(rel) = 'SAVED' OR rel.score = 1.0"
	}

	records, err := r.driver.RunQuery(ctx, source+`
		WITH DISTINCT m
		MATCH `+pattern+`
		WITH `+name+` AS name, count(DISTINCT m) AS films
		RETURN name
		ORDER BY films DESC, name
		LIMIT $limit
	`, map[string]interface{}{"uid": userID, "country": country, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("GetTopNames %s query: %w", dimension, err)
	}
	names := make([]string, 0, len(records))
	for _, rec := range records {
		v, _ := rec.Get("name")
		if s := strVal(v); s != "" {
			names = append(names, s)
		}
	}
	return names, nil
}

// GetDismissedIDs returns the TMDB IDs of films a user dismissed.
func (r *MovieRepository) GetDismissedIDs(ctx context.Context, userID string) (map[int64]bool, error) {
	records, err := r.driver.RunQuery(ctx, `
		MATCH (:User {id: $uid})-[:DISMISSED]->(m:Movie)
		RETURN m.tmdb_id AS tmdb_id
	`, map[string]interface{}{"uid": userID})
	if err != nil {
		return nil, fmt.Errorf("GetDismissedIDs query: %w", err)
	}
	ids := make(map[int64]bool, len(records))
	for _, rec := range records {
		v, _ := rec.Get("tmdb_id")
		ids[int64Val(v)] = true
	}
	return ids, nil
}

// moviesFromRecords converts records with m, genres and providers fields, one film per record.
func moviesFromRecords(records []*neo4j.Record) []models.Movie {
	movies := make([]models.Movie, 0, len(records))
	for _, rec := range records {
		node, _ := rec.Get("m")
		m := movieNodeToModel(node)
		if v, ok := rec.Get("genres"); ok {
			m.Genres = toGenres(v)
		}
		if v, ok := rec.Get("providers"); ok {
			m.Providers = toProviders(v)
		}
		movies = append(movies, *m)
	}
	return movies
}

// stringList reads a list of strings from a record field, without empty entries.
func stringList(rec *neo4j.Record, field string) []string {
	v, _ := rec.Get(field)
	list, _ := v.([]interface{})
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s := strVal(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// optionalFloat returns a query parameter that is null when p is nil.
func optionalFloat(p *float64) interface{} {
	if p == nil {
		return nil
	}
	return *p
}

// floatPtr returns nil for a missing node property, so that unknown differs from 0.
func floatPtr(v interface{}) *float64 {
	if v == nil {
		return nil
	}
	f := float64Val(v)
	return &f
}
