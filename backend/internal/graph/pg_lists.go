package graph

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// Both orders are those of an index of titles. A query that uses one for its page and not only for
// the place finds the first films in the index and does not have to read and sort all of them.
const (
	byScore      = `t.cinova_score DESC, t.popularity DESC, t.tmdb_id`
	byPopularity = `t.popularity DESC, t.cinova_score DESC, t.tmdb_id`
)

// GetTrending returns the films that are available in a country, the best score first.
func (r *PostgresRepository) GetTrending(ctx context.Context, country string, limit int) ([]models.Movie, error) {
	movies, err := r.queryMovies(ctx, `
		WITH page AS (
		    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY `+byScore+`) AS place
		    FROM titles t
		    WHERE t.media_type = 'movie' AND `+available+`
		    ORDER BY `+byScore+` LIMIT $2
		)`+pageTail, clean(country), limit)
	if err != nil {
		return nil, fmt.Errorf("GetTrending: %w", err)
	}
	return movies, nil
}

// GetPopular returns the films that are available in a country, the most popular first.
func (r *PostgresRepository) GetPopular(ctx context.Context, country string, limit, offset int) ([]models.Movie, error) {
	movies, err := r.queryMovies(ctx, `
		WITH page AS (
		    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY `+byPopularity+`) AS place
		    FROM titles t
		    WHERE t.media_type = 'movie' AND `+available+`
		    ORDER BY `+byPopularity+` LIMIT $2 OFFSET $3
		)`+pageTail, clean(country), limit, offset)
	if err != nil {
		return nil, fmt.Errorf("GetPopular: %w", err)
	}
	return movies, nil
}

// jitter gives a list that is sorted by agedScore another order each time.
const jitter = ` * (0.4 + random() * 0.6)`

// The names n that a title is linked to by x, those of providers in the country $1.
const (
	genreLinks    = `title_genres x JOIN genres n ON n.id = x.genre_id`
	themeLinks    = `title_tags x JOIN tags n ON n.id = x.tag_id AND n.kind = 'theme'`
	moodLinks     = `title_tags x JOIN tags n ON n.id = x.tag_id AND n.kind = 'mood'`
	providerLinks = `title_providers x JOIN providers n ON n.provider_id = x.provider_id AND x.country = $1`
)

// GetReels returns films for the full-screen vertical feed: those with a vertical trailer that
// can be embedded. The country only decides which providers a film shows. It is no filter
// (docs/PRINCIPLES.md, rule 2).
func (r *PostgresRepository) GetReels(ctx context.Context, country string, limit int) ([]models.Movie, error) {
	movies, err := r.queryMovies(ctx, `
		WITH page AS (
		    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY `+agedScore+jitter+` DESC) AS place
		    FROM titles t
		    WHERE t.media_type = 'movie' AND t.vertical_trailer_youtube_key NOT IN ('', 'NOT_FOUND')
		    ORDER BY place LIMIT $2
		)`+pageTail, clean(country), limit)
	if err != nil {
		return nil, fmt.Errorf("GetReels: %w", err)
	}
	return movies, nil
}

// GetDiscoverMosaic returns good films that are available in a country, for the Discover grid.
// A filtered feed has a fixed order: it can be shorter than a few pages, where a new random
// order per page would repeat some films and never show others.
func (r *PostgresRepository) GetDiscoverMosaic(ctx context.Context, country string, filter models.DiscoverFilter, limit, offset int) ([]models.Movie, error) {
	args := []any{clean(country), limit, offset}
	conditions := ""
	add := func(value, links string) {
		if value != "" {
			args = append(args, strings.ToLower(clean(value)))
			conditions += fmt.Sprintf(` AND EXISTS (
				SELECT 1 FROM %s
				WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id AND n.name_lower = $%d)`, links, len(args))
		}
	}
	add(filter.Genre, genreLinks)
	add(filter.Theme, themeLinks)
	add(filter.Mood, moodLinks)
	add(filter.Provider, providerLinks)
	rank := agedScore
	if filter.IsZero() {
		rank += jitter
	}

	movies, err := r.queryMovies(ctx, `
		WITH page AS (
		    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY `+rank+` DESC, t.tmdb_id) AS place
		    FROM titles t
		    WHERE t.media_type = 'movie' AND t.poster_path <> '' AND t.cinova_score > 50 AND `+available+conditions+`
		    ORDER BY place LIMIT $2 OFFSET $3
		)`+pageTail, args...)
	if err != nil {
		return nil, fmt.Errorf("GetDiscoverMosaic: %w", err)
	}
	return movies, nil
}

// GetRecommendations returns the best films with a genre of a film that the owner liked, without
// those that the owner rated or dismissed. It is empty for somebody who liked nothing. The owner
// is an account or an anonymous session: no two of them have the same ID, so the type is not needed.
func (r *PostgresRepository) GetRecommendations(ctx context.Context, ownerID, _, country string, limit int) ([]models.Movie, error) {
	movies, err := r.queryMovies(ctx, `
		WITH liked_genres AS MATERIALIZED (
		    SELECT DISTINCT x.genre_id
		    FROM user_titles u JOIN title_genres x USING (media_type, tmdb_id)
		    WHERE u.owner_id = $2 AND u.media_type = 'movie' AND u.kind = 'RATED' AND u.score = 1
		), page AS (
		    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY `+byScore+`) AS place
		    FROM titles t
		    WHERE t.media_type = 'movie' AND t.cinova_score > 60 AND `+available+`
		      AND EXISTS (SELECT 1 FROM title_genres x JOIN liked_genres USING (genre_id)
		                  WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id)
		      AND NOT EXISTS (SELECT 1 FROM user_titles u
		                      WHERE u.owner_id = $2 AND u.kind IN ('RATED', 'DISMISSED')
		                        AND u.media_type = t.media_type AND u.tmdb_id = t.tmdb_id)
		    ORDER BY `+byScore+` LIMIT $3
		)`+pageTail, clean(country), ownerID, limit)
	if err != nil {
		return nil, fmt.Errorf("GetRecommendations: %w", err)
	}
	return movies, nil
}

// GetNewReleases returns films released between since and until (YYYY-MM-DD, inclusive), newest
// first. They need not be available in the country yet.
func (r *PostgresRepository) GetNewReleases(ctx context.Context, country, since, until string, limit int) ([]models.Movie, error) {
	movies, err := r.queryMovies(ctx, `
		WITH page AS (
		    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY t.released DESC, t.tmdb_id) AS place
		    FROM titles t
		    WHERE t.media_type = 'movie' AND t.released BETWEEN $2 AND $3 AND t.poster_path <> ''
		    ORDER BY place LIMIT $4
		)`+pageTail, clean(country), since, until, limit)
	if err != nil {
		return nil, fmt.Errorf("GetNewReleases: %w", err)
	}
	return movies, nil
}

// GetAwardedMovies returns films that won awards, best first with the usual age bias.
func (r *PostgresRepository) GetAwardedMovies(ctx context.Context, country string, limit int) ([]AwardedMovie, error) {
	rows, _ := r.pool.Query(ctx, `
		WITH page AS (
		    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY `+agedScore+` DESC, t.tmdb_id) AS place
		    FROM titles t
		    WHERE t.media_type = 'movie' AND t.poster_path <> '' AND `+available+`
		      AND EXISTS (SELECT 1 FROM title_awards x
		                  WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id AND NOT x.is_nomination)
		    ORDER BY place LIMIT $2
		)`+pageColumns+`, (
			SELECT array_agg(DISTINCT n.award_name ORDER BY n.award_name)
			FROM title_awards x JOIN awards n ON n.wikidata_id = x.award_id
			WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id AND NOT x.is_nomination)`+pageJoin,
		clean(country), limit)
	movies, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (m AwardedMovie, err error) {
		err = row.Scan(append(pageFields(&m.Movie), &m.Awards)...)
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("GetAwardedMovies: %w", err)
	}
	return movies, nil
}

// GetHomeSeeds returns the films a user most recently liked or saved.
func (r *PostgresRepository) GetHomeSeeds(ctx context.Context, userID string, limit int) ([]HomeSeed, error) {
	rows, _ := r.pool.Query(ctx, `
		SELECT t.tmdb_id, t.title, bool_or(u.kind = 'RATED')
		FROM user_titles u JOIN titles t USING (media_type, tmdb_id)
		WHERE u.owner_id = $1 AND u.media_type = 'movie' AND (u.kind = 'SAVED' OR u.score = 1)
		GROUP BY t.tmdb_id, t.title
		ORDER BY max(u.acted_at) DESC, t.tmdb_id
		LIMIT $2`, userID, limit)
	seeds, err := pgx.CollectRows(rows, pgx.RowToStructByPos[HomeSeed])
	if err != nil {
		return nil, fmt.Errorf("GetHomeSeeds: %w", err)
	}
	return seeds, nil
}

// GetSimilarMovies returns films that share themes, moods and genres with a seed film.
// Films the user already rated, saved or dismissed are left out.
func (r *PostgresRepository) GetSimilarMovies(ctx context.Context, seedID int64, userID, country string, limit int) ([]SimilarMovie, error) {
	rows, _ := r.pool.Query(ctx, `
		WITH same_genres AS (
		    SELECT o.tmdb_id, count(*) AS n
		    FROM title_genres s JOIN title_genres o USING (media_type, genre_id)
		    WHERE s.media_type = 'movie' AND s.tmdb_id = $2 AND o.tmdb_id <> $2
		    GROUP BY o.tmdb_id
		), same_tags AS (
		    SELECT o.tmdb_id, count(*) AS n
		    FROM title_tags s JOIN title_tags o USING (media_type, tag_id)
		    WHERE s.media_type = 'movie' AND s.tmdb_id = $2 AND o.tmdb_id <> $2
		    GROUP BY o.tmdb_id
		), matches AS (
		    SELECT tmdb_id, COALESCE(g.n, 0) + COALESCE(k.n, 0) AS overlap
		    FROM same_genres g FULL JOIN same_tags k USING (tmdb_id)
		), ranked AS (
		    SELECT t.media_type, t.tmdb_id, o.overlap * `+agedScore+` AS rank
		    FROM matches o JOIN titles t ON t.media_type = 'movie' AND t.tmdb_id = o.tmdb_id
		    WHERE t.poster_path <> ''
		), page AS ( -- from the best rank down, so the conditions are asked only until the page is full
		    SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY t.rank DESC, t.tmdb_id) AS place
		    FROM ranked t
		    WHERE `+available+`
		      AND NOT EXISTS (SELECT 1 FROM user_titles u
		                      WHERE u.owner_id = $3 AND u.media_type = t.media_type AND u.tmdb_id = t.tmdb_id)
		    ORDER BY t.rank DESC, t.tmdb_id LIMIT $4
		)`+pageColumns+`, COALESCE((
			SELECT array_agg(n.name ORDER BY n.name)
			FROM title_tags s JOIN title_tags o USING (media_type, tag_id) JOIN tags n ON n.id = tag_id
			WHERE n.kind = 'theme' AND s.tmdb_id = $2 AND o.media_type = t.media_type AND o.tmdb_id = t.tmdb_id
		), (
			SELECT array_agg(n.name ORDER BY n.name)
			FROM title_genres s JOIN title_genres o USING (media_type, genre_id) JOIN genres n ON n.id = genre_id
			WHERE s.tmdb_id = $2 AND o.media_type = t.media_type AND o.tmdb_id = t.tmdb_id
		), '{}')`+pageJoin, clean(country), seedID, userID, limit)
	movies, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (m SimilarMovie, err error) {
		err = row.Scan(append(pageFields(&m.Movie), &m.Shared)...)
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("GetSimilarMovies: %w", err)
	}
	return movies, nil
}

// GetTopNames returns the most common names on a taste dimension: "provider", "theme" or "mood".
// With a user ID it counts the films that user liked or saved. Without one it counts all good
// films that are available in the country.
func (r *PostgresRepository) GetTopNames(ctx context.Context, dimension, userID, country string, limit int) ([]string, error) {
	links, ok := map[string]string{
		"provider": providerLinks + ` AND x.type = 'flatrate'`,
		"theme":    themeLinks,
		"mood":     moodLinks,
	}[dimension]
	if !ok {
		return nil, fmt.Errorf("GetTopNames: unknown dimension %q", dimension)
	}
	// With a prepared statement PostgreSQL would soon use one plan for everybody. It reads the whole
	// catalogue also for a person with ten films. In this mode it makes a plan for each call.
	rows, _ := r.pool.Query(ctx, `
		WITH films AS (
		    SELECT t.tmdb_id FROM titles t
		    WHERE $2 = '' AND t.media_type = 'movie' AND t.cinova_score > 50 AND `+available+`
		    UNION ALL
		    SELECT u.tmdb_id FROM user_titles u
		    WHERE u.owner_id = $2 AND u.media_type = 'movie' AND (u.kind = 'SAVED' OR u.score = 1)
		)
		SELECT n.name
		FROM `+links+` JOIN films USING (tmdb_id)
		WHERE x.media_type = 'movie'
		GROUP BY n.name
		ORDER BY count(DISTINCT tmdb_id) DESC, n.name
		LIMIT $3`, pgx.QueryExecModeCacheDescribe, clean(country), userID, limit)
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("GetTopNames %s: %w", dimension, err)
	}
	return names, nil
}

// GetDismissedIDs returns the TMDB IDs of the films a user dismissed.
func (r *PostgresRepository) GetDismissedIDs(ctx context.Context, userID string) (map[int64]bool, error) {
	rows, _ := r.pool.Query(ctx, `
		SELECT tmdb_id FROM user_titles WHERE owner_id = $1 AND kind = 'DISMISSED' AND media_type = 'movie'`, userID)
	list, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("GetDismissedIDs: %w", err)
	}
	ids := make(map[int64]bool, len(list))
	for _, id := range list {
		ids[id] = true
	}
	return ids, nil
}
