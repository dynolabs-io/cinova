package graph

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// actingOwner finds the account or the open session that acts, and holds its row until the
// action is stored. A merge or a deletion that begins meanwhile waits, and then sees the action.
// An action that has to wait for one of them finds nobody afterwards. For a session this needs
// FOR SHARE: a merge does not change its key, so it would not stop FOR KEY SHARE.
var actingOwner = map[string]string{
	"User":    `SELECT id FROM users WHERE id = $1 FOR KEY SHARE`,
	"Session": `SELECT uuid AS id FROM anonymous_sessions WHERE uuid = $1 AND merged_at IS NULL FOR SHARE`,
}

// ErrNobodyActs is the error of an action whose account was deleted, or whose session was deleted
// or merged into an account. The person must not see an action as done that is not stored.
var ErrNobodyActs = errors.New("the account does not exist, or the session was merged into one")

// act runs the statement of an action. It reads who acts from the table "owner"; $2 is the media
// type and $3 the TMDB number.
func (r *PostgresRepository) act(ctx context.Context, ownerID, ownerType string, tmdbID int, mediaType, statement string, more ...any) error {
	if err := checkMediaType(mediaType); err != nil {
		return err
	}
	owner, ok := actingOwner[ownerType]
	if !ok {
		return fmt.Errorf("unknown owner type %q", ownerType)
	}
	var found bool
	err := r.pool.QueryRow(ctx, `
		WITH owner AS (`+owner+`), action AS (`+statement+`)
		SELECT EXISTS (SELECT 1 FROM owner)`,
		append([]any{ownerID, mediaType, tmdbID}, more...)...).Scan(&found)
	if err != nil {
		return err
	}
	if !found {
		return ErrNobodyActs
	}
	return nil
}

// storeAction stores what an owner did with a title, in place of an earlier action of this kind.
// It stores nothing for a title that is not there. The score is nil unless it is a rating.
func (r *PostgresRepository) storeAction(ctx context.Context, kind, ownerID, ownerType string, tmdbID int, mediaType string, score any) error {
	// What a person does now always counts, also when the stored time is ahead of the clock: the
	// database can move to a machine that is behind. The time does not go back, or a merge could
	// prefer something older
	err := r.act(ctx, ownerID, ownerType, tmdbID, mediaType, `
		INSERT INTO user_titles (owner_id, kind, media_type, tmdb_id, score, acted_at)
		SELECT owner.id, $4::text, t.media_type, t.tmdb_id, $5::float8, now()
		FROM owner, titles t
		WHERE t.media_type = $2 AND t.tmdb_id = $3
		ON CONFLICT (owner_id, kind, media_type, tmdb_id) DO UPDATE
		SET score = excluded.score, acted_at = greatest(user_titles.acted_at, excluded.acted_at)`, kind, score)
	if err != nil {
		return fmt.Errorf("store action %s: %w", kind, err)
	}
	return nil
}

// RateTitle stores a rating of an owner: 1 for a like, -1 for a dislike. ownerType is "User" or
// "Session".
func (r *PostgresRepository) RateTitle(ctx context.Context, ownerID string, ownerType string, tmdbID int, mediaType string, score float64) error {
	return r.storeAction(ctx, "RATED", ownerID, ownerType, tmdbID, mediaType, score)
}

// SaveTitle puts a title on the watchlist of an owner.
func (r *PostgresRepository) SaveTitle(ctx context.Context, ownerID string, ownerType string, tmdbID int, mediaType string) error {
	return r.storeAction(ctx, "SAVED", ownerID, ownerType, tmdbID, mediaType, nil)
}

// DismissTitle keeps a title out of the recommendations of an owner.
func (r *PostgresRepository) DismissTitle(ctx context.Context, ownerID string, ownerType string, tmdbID int, mediaType string) error {
	return r.storeAction(ctx, "DISMISSED", ownerID, ownerType, tmdbID, mediaType, nil)
}

// UnsaveTitle takes a title off the watchlist of an owner.
func (r *PostgresRepository) UnsaveTitle(ctx context.Context, ownerID string, ownerType string, tmdbID int, mediaType string) error {
	err := r.act(ctx, ownerID, ownerType, tmdbID, mediaType, `
		DELETE FROM user_titles u USING owner
		WHERE u.owner_id = owner.id AND u.kind = 'SAVED' AND u.media_type = $2 AND u.tmdb_id = $3`)
	if err != nil {
		return fmt.Errorf("UnsaveTitle: %w", err)
	}
	return nil
}

// GetWatchlist returns the films and shows on the watchlist of an owner, the last saved first.
// They come with their providers in all countries.
func (r *PostgresRepository) GetWatchlist(ctx context.Context, ownerID string, _ string) ([]models.Movie, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+movieColumns+`, `+titleGenres+`, (
			SELECT jsonb_agg(jsonb_build_object('provider_id', p.provider_id, 'provider_name', p.name,
			                                    'logo_path', p.logo_path, 'type', x.type)
			                 ORDER BY p.display_priority, p.provider_id, x.type)
			FROM (SELECT DISTINCT a.provider_id, a.type FROM title_providers a
			      WHERE a.media_type = t.media_type AND a.tmdb_id = t.tmdb_id) x
			JOIN providers p USING (provider_id))
		FROM user_titles u JOIN titles t USING (media_type, tmdb_id)
		WHERE u.owner_id = $1 AND u.kind = 'SAVED'
		ORDER BY u.acted_at DESC, t.media_type, t.tmdb_id`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("GetWatchlist: %w", err)
	}
	movies, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (m models.Movie, err error) {
		err = row.Scan(pageFields(&m)...)
		if m.MediaType == "tv" {
			// The app has never got these fields of a show here
			m.WikidataID, m.OriginalLanguage, m.TrailerYouTubeKey, m.PlotSummary, m.CinovaEditorial = "", "", "", "", ""
		}
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("GetWatchlist: %w", err)
	}
	return movies, nil
}

// GetSavedMovies returns the movies on the watchlists of several owners, by owner ID.
func (r *PostgresRepository) GetSavedMovies(ctx context.Context, _ string, ownerIDs []string) (map[string][]models.SavedMovie, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT u.owner_id, t.tmdb_id, t.title, u.acted_at
		FROM user_titles u JOIN titles t USING (media_type, tmdb_id)
		WHERE u.owner_id = ANY($1) AND u.kind = 'SAVED' AND u.media_type = 'movie'`, orEmpty(ownerIDs))
	if err != nil {
		return nil, fmt.Errorf("GetSavedMovies: %w", err)
	}
	saved := map[string][]models.SavedMovie{}
	var ownerID string
	var m models.SavedMovie
	_, err = pgx.ForEachRow(rows, []any{&ownerID, &m.TMDBID, &m.Title, &m.SavedAt}, func() error {
		saved[ownerID] = append(saved[ownerID], m)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("GetSavedMovies: %w", err)
	}
	return saved, nil
}

// UpsertScoringProfile stores the scoring profile of an account. It is an error when the account
// does not exist.
func (r *PostgresRepository) UpsertScoringProfile(ctx context.Context, userID string, profile models.ScoringProfile) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO scoring_profiles (user_id, preset, audience, critic, award, prestige, commercial)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (user_id) DO UPDATE
		SET preset = excluded.preset, audience = excluded.audience, critic = excluded.critic,
		    award = excluded.award, prestige = excluded.prestige, commercial = excluded.commercial`,
		userID, profile.Preset, profile.Audience, profile.Critic, profile.Award, profile.Prestige, profile.Commercial)
	if err != nil {
		return fmt.Errorf("UpsertScoringProfile: %w", err)
	}
	return nil
}

// GetScoringProfile returns the scoring profile of an account, or the default if it has none.
func (r *PostgresRepository) GetScoringProfile(ctx context.Context, userID string) (models.ScoringProfile, error) {
	var p models.ScoringProfile
	err := r.pool.QueryRow(ctx, `
		SELECT preset, audience, critic, award, prestige, commercial FROM scoring_profiles WHERE user_id = $1`,
		userID).Scan(&p.Preset, &p.Audience, &p.Critic, &p.Award, &p.Prestige, &p.Commercial)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return models.ScoringProfile{}, fmt.Errorf("GetScoringProfile: %w", err)
	}
	if p.Preset == "" { // no profile, or one with weights of its own
		p.Preset = "mainstream"
	}
	return p, nil
}
