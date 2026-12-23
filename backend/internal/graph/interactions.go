package graph

import (
	"context"
	"fmt"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// titleLabel is the node label for a media type. A movie and a TV show can have
// the same TMDB ID, so the ID alone does not identify a title.
func titleLabel(mediaType string) string {
	if mediaType == "tv" {
		return "TVShow"
	}
	return "Movie"
}

// RateTitle creates or updates a RATED relationship from an owner (User or Session)
// to a Movie or TVShow node. ownerType should be "User" or "Session".
func (r *MovieRepository) RateTitle(ctx context.Context, ownerID string, ownerType string, tmdbID int, mediaType string, score float64) error {
	cypher := fmt.Sprintf(`
		MERGE (owner:%s {id: $owner_id})
		WITH owner
		MATCH (n:%s {tmdb_id: $tmdb_id})
		MERGE (owner)-[rel:RATED]->(n)
		SET rel.score      = $score,
		    rel.updated_at = $updated_at
	`, ownerType, titleLabel(mediaType))

	return r.driver.RunWriteUnit(ctx, cypher, map[string]interface{}{
		"owner_id":   ownerID,
		"tmdb_id":    tmdbID,
		"score":      score,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
	})
}

// SaveTitle creates a SAVED relationship from an owner to a title (watchlist).
func (r *MovieRepository) SaveTitle(ctx context.Context, ownerID string, ownerType string, tmdbID int, mediaType string) error {
	cypher := fmt.Sprintf(`
		MERGE (owner:%s {id: $owner_id})
		WITH owner
		MATCH (n:%s {tmdb_id: $tmdb_id})
		MERGE (owner)-[rel:SAVED]->(n)
		SET rel.saved_at = $saved_at
	`, ownerType, titleLabel(mediaType))

	return r.driver.RunWriteUnit(ctx, cypher, map[string]interface{}{
		"owner_id": ownerID,
		"tmdb_id":  tmdbID,
		"saved_at": time.Now().UTC().Format(time.RFC3339),
	})
}

// DismissTitle creates a DISMISSED relationship from an owner to a title.
// Dismissed titles are excluded from future recommendations.
func (r *MovieRepository) DismissTitle(ctx context.Context, ownerID string, ownerType string, tmdbID int, mediaType string) error {
	cypher := fmt.Sprintf(`
		MERGE (owner:%s {id: $owner_id})
		WITH owner
		MATCH (n:%s {tmdb_id: $tmdb_id})
		MERGE (owner)-[rel:DISMISSED]->(n)
		SET rel.dismissed_at = $dismissed_at
	`, ownerType, titleLabel(mediaType))

	return r.driver.RunWriteUnit(ctx, cypher, map[string]interface{}{
		"owner_id":     ownerID,
		"tmdb_id":      tmdbID,
		"dismissed_at": time.Now().UTC().Format(time.RFC3339),
	})
}

// GetWatchlist returns all titles (Movies and TVShows) saved by an owner, ordered by save date descending.
func (r *MovieRepository) GetWatchlist(ctx context.Context, ownerID string, ownerType string) ([]models.Movie, error) {
	cypher := fmt.Sprintf(`
		MATCH (owner:%s {id: $owner_id})-[rel:SAVED]->(n)
		WHERE n:Movie OR n:TVShow
		OPTIONAL MATCH (n)-[:IN_GENRE]->(g:Genre)
		OPTIONAL MATCH (n)-[avail:AVAILABLE_ON]->(prov:Provider)
		RETURN n,
		       labels(n)                                                  AS node_labels,
		       rel.saved_at                                               AS saved_at,
		       collect(DISTINCT {id: g.id, name: g.name})                AS genres,
		       collect(DISTINCT {provider_id: prov.provider_id,
		                          provider_name: prov.provider_name,
		                          logo_path: prov.logo_path,
		                          type: avail.type})                      AS providers
		ORDER BY rel.saved_at DESC
	`, ownerType)

	records, err := r.driver.RunQuery(ctx, cypher, map[string]interface{}{
		"owner_id": ownerID,
	})
	if err != nil {
		return nil, fmt.Errorf("GetWatchlist query: %w", err)
	}

	movies := make([]models.Movie, 0, len(records))
	for _, rec := range records {
		node, _ := rec.Get("n")
		// Determine media type from labels to set correct title field
		mediaType := "movie"
		if labels, ok := rec.Get("node_labels"); ok {
			if labelList, ok := labels.([]interface{}); ok {
				for _, l := range labelList {
					if s, ok := l.(string); ok && s == "TVShow" {
						mediaType = "tv"
						break
					}
				}
			}
		}
		var m *models.Movie
		if mediaType == "tv" {
			// Convert TVShow node to Movie-shaped response for unified list
			show := tvNodeToModel(node)
			m = &models.Movie{
				TMDBID:         show.TMDBID,
				MediaType:      "tv",
				Title:          show.Name,
				OriginalTitle:  show.OriginalName,
				Tagline:        show.Tagline,
				Overview:       show.Overview,
				ReleaseDate:    show.FirstAirDate,
				VoteAverage:    show.VoteAverage,
				VoteCount:      show.VoteCount,
				Popularity:     show.Popularity,
				PosterPath:     show.PosterPath,
				BackdropPath:   show.BackdropPath,
				CinovaScore:    show.CinovaScore,
				CinovaSynopsis: show.CinovaSynopsis,
			}
		} else {
			m = movieNodeToModel(node)
		}
		if v, ok := rec.Get("genres"); ok {
			m.Genres = toGenres(v)
		}
		if v, ok := rec.Get("providers"); ok {
			m.Providers = toProviders(v)
		}
		movies = append(movies, *m)
	}
	return movies, nil
}

// GetSavedMovies returns the movies on the watchlists of several owners, by owner ID.
func (r *MovieRepository) GetSavedMovies(ctx context.Context, ownerType string, ownerIDs []string) (map[string][]models.SavedMovie, error) {
	records, err := r.driver.RunQuery(ctx, fmt.Sprintf(`
		UNWIND $owner_ids AS owner_id
		MATCH (:%s {id: owner_id})-[rel:SAVED]->(m:Movie)
		RETURN owner_id, m.tmdb_id AS tmdb_id, m.title AS title, rel.saved_at AS saved_at
	`, ownerType), map[string]interface{}{"owner_ids": ownerIDs})
	if err != nil {
		return nil, fmt.Errorf("GetSavedMovies query: %w", err)
	}

	saved := map[string][]models.SavedMovie{}
	for _, rec := range records {
		row := rec.AsMap()
		savedAt, err := time.Parse(time.RFC3339, strVal(row["saved_at"]))
		if err != nil {
			return nil, fmt.Errorf("GetSavedMovies saved_at: %w", err)
		}
		ownerID := strVal(row["owner_id"])
		saved[ownerID] = append(saved[ownerID], models.SavedMovie{
			TMDBID: int64Val(row["tmdb_id"]), Title: strVal(row["title"]), SavedAt: savedAt,
		})
	}
	return saved, nil
}

// DeleteOwners deletes users and anonymous sessions with their ratings, watchlist and dismissals.
func (r *MovieRepository) DeleteOwners(ctx context.Context, ids []string) error {
	err := r.driver.RunWriteUnit(ctx, `
		MATCH (o) WHERE (o:User OR o:Session) AND o.id IN $ids
		DETACH DELETE o
	`, map[string]interface{}{"ids": ids})
	if err != nil {
		return fmt.Errorf("DeleteOwners: %w", err)
	}
	return nil
}

// MergeSessionsToUser moves the ratings, watchlist and dismissals of anonymous
// sessions to a user and deletes the sessions. This is called when someone signs up
// or signs in. If a title has several ratings, one of the user included, the latest
// wins. The same goes for saves and dismissals.
func (r *MovieRepository) MergeSessionsToUser(ctx context.Context, sessionUUIDs []string, userID string) error {
	params := map[string]interface{}{"session_ids": sessionUUIDs, "user_id": userID}
	if err := r.driver.RunWriteUnit(ctx, `MERGE (:User {id: $user_id})`, params); err != nil {
		return fmt.Errorf("MergeSessionsToUser ensure user: %w", err)
	}

	for _, rel := range []struct{ name, time string }{
		{"RATED", "updated_at"}, {"SAVED", "saved_at"}, {"DISMISSED", "dismissed_at"},
	} {
		// The times are RFC 3339 in UTC, so they sort as text
		if err := r.driver.RunWriteUnit(ctx, fmt.Sprintf(`
			MATCH (s:Session)-[old:%[1]s]->(n)
			WHERE s.id IN $session_ids
			WITH n, old ORDER BY old.%[2]s
			WITH n, collect(old) AS olds
			WITH n, olds, last(olds) AS latest
			MATCH (u:User {id: $user_id})
			MERGE (u)-[merged:%[1]s]->(n)
			SET merged += CASE
			    WHEN merged.%[2]s IS NULL OR merged.%[2]s < latest.%[2]s THEN properties(latest)
			    ELSE {}
			END
			FOREACH (o IN olds | DELETE o)
		`, rel.name, rel.time), params); err != nil {
			return fmt.Errorf("MergeSessionsToUser %s: %w", rel.name, err)
		}
	}

	if err := r.driver.RunWriteUnit(ctx, `
		MATCH (s:Session) WHERE s.id IN $session_ids
		DETACH DELETE s
	`, params); err != nil {
		return fmt.Errorf("MergeSessionsToUser delete sessions: %w", err)
	}
	return nil
}
