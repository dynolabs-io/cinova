package graph

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// conditions are what the titles of a search must meet. The SQL is made of the fixed pieces in
// this file only: what a user or a model wrote is always a parameter.
type conditions struct {
	sql  string
	args []any
}

// add takes a piece of SQL about the title t, in which ? stands for the value.
func (c *conditions) add(piece string, value any) {
	c.args = append(c.args, value)
	c.sql += "\n AND " + strings.ReplaceAll(piece, "?", "$"+strconv.Itoa(len(c.args)))
}

// What a title is linked to, for linked.
const (
	genresOfTitle    = `title_genres x JOIN genres g ON g.id = x.genre_id`
	tagsOfTitle      = `title_tags x JOIN tags g ON g.id = x.tag_id`
	peopleOfTitle    = `title_people x JOIN people p ON p.tmdb_id = x.person_id`
	providersOfTitle = `title_providers x JOIN providers p ON p.provider_id = x.provider_id`
)

// linked is the condition that the title has such a link. It is an IN and not an EXISTS about t,
// so that PostgreSQL searches the names once and not once per title.
func linked(links, where string) string {
	return `(t.media_type, t.tmdb_id) IN (SELECT x.media_type, x.tmdb_id FROM ` + links + ` WHERE ` + where + `)`
}

// containsAny is the condition that at least one text of the list ? is in the column. An empty
// list is in none.
func containsAny(column string) string {
	return `EXISTS (SELECT 1 FROM unnest(?::text[]) w WHERE strpos(` + column + `, w) > 0)`
}

// cleanAll leaves out what clean makes empty: an empty text is in every name.
func cleanAll(ss []string) []string {
	out := []string{}
	for _, s := range ss {
		if c := clean(s); c != "" || s == "" {
			out = append(out, c)
		}
	}
	return out
}

// bestTitles returns the titles that meet the conditions, best score first. The first two
// arguments are the country and the limit.
func (r *PostgresRepository) bestTitles(ctx context.Context, c conditions) ([]models.Movie, error) {
	sql := `
		WITH page AS (
		    SELECT t.media_type, t.tmdb_id,
		           row_number() OVER (ORDER BY t.cinova_score DESC, t.popularity DESC, t.tmdb_id, t.media_type) AS place
		    FROM titles t WHERE true` + c.sql + `
		    ORDER BY place LIMIT $2
		)` + pageTail
	// With a prepared statement PostgreSQL would soon use one plan for all lists of words, which
	// was up to four times as slow. In this mode it makes a plan for each search.
	return r.queryMovies(ctx, sql, append([]any{pgx.QueryExecModeCacheDescribe}, c.args...)...)
}

// SearchTitles returns the films and shows that match the filter, best score first.
func (r *PostgresRepository) SearchTitles(ctx context.Context, f SearchFilter, country string, limit int) ([]models.SearchResult, error) {
	title, people := fold(clean(f.Title)), foldAll(cleanAll(f.People))
	if (f.Title != "" && title == "") || len(people) < len(f.People) {
		return []models.SearchResult{}, nil // asked for something without a letter: not the same as no filter
	}

	c := conditions{args: []any{clean(country), limit}}
	if f.MediaType != "" {
		if err := checkMediaType(f.MediaType); err != nil {
			return nil, fmt.Errorf("SearchTitles: %w", err)
		}
		c.add(`t.media_type = ?`, f.MediaType)
	}
	if title != "" {
		c.add(linked(`title_search x`, `strpos(x.title_fold, ?) > 0`), title)
	}
	for _, names := range f.Genres {
		c.add(linked(genresOfTitle, containsAny(`g.name_lower`)), lowerAll(cleanAll(names)))
	}
	for _, person := range people {
		c.add(linked(peopleOfTitle, `strpos(p.name_fold, ?) > 0`), person)
	}
	if len(f.Providers) > 0 {
		c.add(linked(providersOfTitle, `x.country = $1 AND `+containsAny(`p.name_key`)), providerKeys(cleanAll(f.Providers)))
	}
	if len(f.Topics) > 0 {
		c.add(`(t.media_type, t.tmdb_id) IN (
			SELECT x.media_type, x.tmdb_id FROM title_search x WHERE `+containsAny(`x.topic_text`)+`
			UNION ALL
			SELECT x.media_type, x.tmdb_id FROM `+tagsOfTitle+` WHERE `+containsAny(`g.topic_text`)+`)`,
			mapNonEmpty(cleanAll(f.Topics), topicKey))
	}
	if f.MinYear > 0 {
		c.add(`t.released >= ?`, fmt.Sprintf("%04d-01-01", f.MinYear))
	}
	if f.MaxYear > 0 {
		c.add(`t.released <> '' AND t.released <= ?`, fmt.Sprintf("%04d-12-31", f.MaxYear))
	}
	if f.MinRating != 0 {
		c.add(`t.vote_average >= ?`, f.MinRating)
	}
	if f.MaxRuntime != 0 {
		c.add(`t.runtime > 0 AND t.runtime <= ?::bigint`, f.MaxRuntime)
	}

	found, err := r.bestTitles(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("SearchTitles: %w", err)
	}
	results := make([]models.SearchResult, len(found))
	for i, m := range found {
		results[i] = models.SearchResult{
			TMDBID: m.TMDBID, MediaType: m.MediaType, Title: m.Title, PosterPath: m.PosterPath,
			ReleaseYear: yearOf(m.ReleaseDate), VoteAverage: m.VoteAverage, CinovaScore: m.CinovaScore,
			Overview: m.Overview, Genres: m.Genres, Providers: m.Providers,
		}
	}
	return results, nil
}

// GetChatCandidates returns up to 20 films that match what the model read from the
// conversation, best score first.
func (r *PostgresRepository) GetChatCandidates(ctx context.Context, f ChatFilters, country string) ([]models.MovieSummary, error) {
	c := conditions{args: []any{clean(country), 20}}
	c.add(`t.media_type = 'movie' AND t.cinova_score >= ?`, f.MinScore)
	if len(f.ExcludeIDs) > 0 {
		c.add(`t.tmdb_id <> ALL(?)`, f.ExcludeIDs)
	}
	if len(f.Genres) > 0 {
		c.add(linked(genresOfTitle, `g.name = ANY(?)`), cleanAll(f.Genres))
	}
	if len(f.Themes) > 0 {
		c.add(linked(tagsOfTitle, `g.kind = 'theme' AND `+containsAny(`g.name_lower`)), lowerAll(cleanAll(f.Themes)))
	}
	if len(f.Moods) > 0 {
		c.add(linked(tagsOfTitle, `g.kind = 'mood' AND `+containsAny(`g.name_lower`)), lowerAll(cleanAll(f.Moods)))
	}
	if len(f.Providers) > 0 {
		c.add(linked(providersOfTitle, `x.country = $1 AND `+containsAny(`p.name_key`)), providerKeys(cleanAll(f.Providers)))
	}
	if len(f.Directors) > 0 {
		c.add(linked(peopleOfTitle, `x.role = 'director' AND `+containsAny(`p.name_fold`)), foldAll(cleanAll(f.Directors)))
	}
	if len(f.Actors) > 0 {
		c.add(linked(peopleOfTitle, `x.role = 'cast' AND `+containsAny(`p.name_fold`)), foldAll(cleanAll(f.Actors)))
	}
	if f.Language != "" { // a film without a language is in none
		c.add(`t.original_language <> '' AND lower(t.original_language) = ?`, strings.ToLower(clean(f.Language)))
	}
	if f.MaxRuntime > 0 {
		c.add(`t.runtime > 0 AND t.runtime <= ?::bigint`, f.MaxRuntime)
	}
	if f.MinYear > 0 {
		c.add(`t.released >= ?`, fmt.Sprintf("%d-01-01", f.MinYear))
	}
	if f.MaxYear > 0 { // not as in SearchTitles: a film without a date passes
		c.add(`t.released <= ?`, fmt.Sprintf("%d-12-31", f.MaxYear))
	}

	found, err := r.bestTitles(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("GetChatCandidates: %w", err)
	}
	candidates := make([]models.MovieSummary, len(found))
	for i, m := range found {
		candidates[i] = models.MovieSummary{
			TMDBID: m.TMDBID, MediaType: m.MediaType, Title: m.Title, PosterPath: m.PosterPath,
			ReleaseYear: yearOf(m.ReleaseDate), CinovaScore: m.CinovaScore,
			Overview: m.Overview, CinovaSynopsis: m.CinovaSynopsis, Genres: m.Genres, Providers: m.Providers,
		}
	}
	return candidates, nil
}

// yearOf returns the year of a date, "" without one.
func yearOf(date string) string {
	if len(date) < 4 {
		return ""
	}
	return date[:4]
}

// GetUserChatContext returns the five most frequent themes of the films that someone rated or
// saved, and the last five saved films. A film that is rated and saved counts twice. The type
// of the owner is not needed: accounts and sessions never share an ID.
func (r *PostgresRepository) GetUserChatContext(ctx context.Context, ownerID, _ string) (*UserChatContext, error) {
	uc := &UserChatContext{}
	err := r.pool.QueryRow(ctx, `
		SELECT ARRAY(
		           SELECT g.name
		           FROM user_titles u JOIN title_tags x USING (media_type, tmdb_id) JOIN tags g ON g.id = x.tag_id
		           WHERE u.owner_id = $1 AND u.kind IN ('RATED', 'SAVED') AND u.media_type = 'movie' AND g.kind = 'theme'
		           GROUP BY g.name ORDER BY count(*) DESC, g.name LIMIT 5),
		       ARRAY(
		           SELECT t.title
		           FROM user_titles u JOIN titles t USING (media_type, tmdb_id)
		           WHERE u.owner_id = $1 AND u.kind = 'SAVED' AND u.media_type = 'movie'
		           ORDER BY u.acted_at DESC, t.tmdb_id LIMIT 5)
	`, ownerID).Scan(&uc.TopThemes, &uc.SavedTitles)
	if err != nil {
		return nil, fmt.Errorf("GetUserChatContext: %w", err)
	}
	return uc, nil
}
