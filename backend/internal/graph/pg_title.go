package graph

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// The lists on the page of the title t. titleTags and titlePeople still need the kind or the role.
const (
	titleTags = `(
		SELECT jsonb_agg(jsonb_build_object('name', g.name, 'score', x.score) ORDER BY x.score DESC, g.name)
		FROM title_tags x JOIN tags g ON g.id = x.tag_id
		WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id AND g.kind = `
	titleThemes = titleTags + `'theme')`
	titleMoods  = titleTags + `'mood')`

	titlePeople = `(
		SELECT jsonb_agg(jsonb_build_object('tmdb_id', p.tmdb_id, 'name', p.name, 'profile_path', p.profile_path,
		                                    'role', x.character, 'order', x.billing,
		                                    'job', CASE x.role WHEN 'director' THEN 'Director' ELSE '' END)
		                 ORDER BY x.billing, p.tmdb_id)
		FROM title_people x JOIN people p ON p.tmdb_id = x.person_id
		WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id AND x.role = `
	titleCast      = titlePeople + `'cast')`
	titleDirectors = titlePeople + `'director')`
	titleCreators  = titlePeople + `'creator')`

	titleAwards = `(
		SELECT jsonb_agg(jsonb_build_object('wikidata_id', a.wikidata_id, 'award_name', a.award_name,
		                                    'ceremony_name', a.ceremony_name, 'year', x.year,
		                                    'recipient_name', x.recipient_name, 'is_nomination', x.is_nomination)
		                 ORDER BY x.is_nomination, x.year DESC, a.award_name, a.wikidata_id)
		FROM title_awards x JOIN awards a ON a.wikidata_id = x.award_id
		WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id)`
)

// GetMovie returns a film with everything but its providers, which depend on the country.
func (r *PostgresRepository) GetMovie(ctx context.Context, tmdbID int) (*models.Movie, error) {
	var m models.Movie
	err := r.pool.QueryRow(ctx, `
		SELECT `+movieColumns+`, t.keywords, `+titleGenres+`, `+titleThemes+`, `+titleMoods+`,
		       `+titleCast+`, `+titleDirectors+`, `+titleAwards+`
		FROM titles t WHERE t.media_type = 'movie' AND t.tmdb_id = $1`, tmdbID,
	).Scan(append(movieFields(&m), &m.Keywords, &m.Genres, &m.Themes, &m.Moods, &m.Cast, &m.Directors, &m.Awards)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("movie %d not found", tmdbID)
	}
	if err != nil {
		return nil, fmt.Errorf("GetMovie query: %w", err)
	}
	return &m, nil
}

// GetTVShow returns a show with everything but its providers.
func (r *PostgresRepository) GetTVShow(ctx context.Context, tmdbID int) (*models.TVShow, error) {
	var s models.TVShow
	err := r.pool.QueryRow(ctx, `
		SELECT `+showColumns+`, t.keywords, `+titleGenres+`, `+titleThemes+`, `+titleMoods+`,
		       `+titleCast+`, `+titleCreators+`
		FROM titles t WHERE t.media_type = 'tv' AND t.tmdb_id = $1`, tmdbID,
	).Scan(append(showFields(&s), &s.Keywords, &s.Genres, &s.Themes, &s.Moods, &s.Cast, &s.Creators)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("tv show %d not found", tmdbID)
	}
	if err != nil {
		return nil, fmt.Errorf("GetTVShow query: %w", err)
	}
	return &s, nil
}

// GetStreamingProviders returns where a title can be seen in a country. A provider that offers it
// in several ways is there once, with the best of them.
func (r *PostgresRepository) GetStreamingProviders(ctx context.Context, tmdbID int, mediaType string, country string) ([]models.Provider, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT ON (p.display_priority, p.provider_id)
		       p.provider_id, p.name, p.logo_path, x.type, x.country
		FROM title_providers x JOIN providers p ON p.provider_id = x.provider_id
		WHERE x.media_type = $1 AND x.tmdb_id = $2 AND x.country = $3
		ORDER BY p.display_priority, p.provider_id, array_position(ARRAY['flatrate', 'free', 'rent', 'buy'], x.type)`,
		mediaType, tmdbID, clean(country))
	if err != nil {
		return nil, fmt.Errorf("GetStreamingProviders query: %w", err)
	}
	providers, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p models.Provider, err error) {
		err = row.Scan(&p.ProviderID, &p.ProviderName, &p.LogoPath, &p.Type, &p.Country)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("GetStreamingProviders query: %w", err)
	}
	return providers, nil
}

// GetPerson returns a person with the films they acted in or directed, the newest first.
func (r *PostgresRepository) GetPerson(ctx context.Context, tmdbID int) (*personWithFilmography, error) {
	var p personWithFilmography
	err := r.pool.QueryRow(ctx, `
		SELECT p.tmdb_id, p.name, p.profile_path, COALESCE((
			SELECT jsonb_agg(jsonb_build_object('tmdb_id', t.tmdb_id, 'title', t.title, 'poster_path', t.poster_path,
			                                    'cinova_score', t.cinova_score, 'year', left(t.released, 4),
			                                    'role', CASE x.role WHEN 'cast' THEN 'ACTED_IN' ELSE 'DIRECTED' END)
			                 ORDER BY t.released DESC, t.tmdb_id, x.role)
			FROM title_people x JOIN titles t ON t.media_type = x.media_type AND t.tmdb_id = x.tmdb_id
			WHERE x.person_id = p.tmdb_id AND x.role IN ('cast', 'director') AND x.media_type = 'movie'), '[]')
		FROM people p WHERE p.tmdb_id = $1`, tmdbID,
	).Scan(&p.Person.TMDBID, &p.Person.Name, &p.Person.ProfilePath, &p.Filmography)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("person %d not found", tmdbID)
	}
	if err != nil {
		return nil, fmt.Errorf("GetPerson query: %w", err)
	}
	return &p, nil
}

// GetAwardWinners returns every film that won, or was nominated for, an award.
// Newest award year first, films without a year last.
func (r *PostgresRepository) GetAwardWinners(ctx context.Context, wikidataID string) (*models.AwardWinners, error) {
	wikidataID = clean(wikidataID)
	var result models.AwardWinners
	err := r.pool.QueryRow(ctx, `SELECT wikidata_id, award_name, ceremony_name FROM awards WHERE wikidata_id = $1`, wikidataID).
		Scan(&result.Award.WikidataID, &result.Award.AwardName, &result.Award.CeremonyName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("award %s not found", wikidataID)
	}
	if err != nil {
		return nil, fmt.Errorf("GetAwardWinners query: %w", err)
	}

	rows, err := r.pool.Query(ctx, `
		SELECT `+movieColumns+`, x.year, x.recipient_name, x.is_nomination
		FROM title_awards x JOIN titles t ON t.media_type = x.media_type AND t.tmdb_id = x.tmdb_id
		WHERE x.award_id = $1 AND x.media_type = 'movie'
		ORDER BY x.year DESC, t.title, t.tmdb_id`, wikidataID)
	if err != nil {
		return nil, fmt.Errorf("GetAwardWinners films: %w", err)
	}
	winners, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (w models.AwardWinner, err error) {
		err = row.Scan(append(movieFields(&w.Movie), &w.AwardYear, &w.RecipientName, &w.IsNomination)...)
		return w, err
	})
	if err != nil {
		return nil, fmt.Errorf("GetAwardWinners films: %w", err)
	}
	result.Winners = dropNominationsOfWinners(winners)
	return &result, nil
}
