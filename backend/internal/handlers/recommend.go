package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

const recCacheTTL = 30 * time.Minute

// recommendations is the part of the graph repository that finds films for a person.
type recommendations interface {
	GetRecommendations(ctx context.Context, ownerID, country string, limit int) ([]models.Movie, error)
	GetTrending(ctx context.Context, country string, limit int) ([]models.Movie, error)
}

// RecommendHandler handles personalized recommendation requests.
type RecommendHandler struct {
	repo  recommendations
	redis *store.RedisStore
}

// NewRecommendHandler creates a new RecommendHandler.
func NewRecommendHandler(repo *graph.Repository, redis *store.RedisStore) *RecommendHandler {
	return &RecommendHandler{repo: repo, redis: redis}
}

// GetRecommendations handles GET /api/v1/recommend?country=US&limit=20
// Returns personalized recommendations based on the user's interaction history.
// Falls back to trending if no interaction history exists.
func (h *RecommendHandler) GetRecommendations(w http.ResponseWriter, r *http.Request) {
	country := r.URL.Query().Get("country")
	if country == "" {
		country = "US"
	}
	_, limit := pageOf(r)

	subjectID, _ := ownerInfo(r)
	cacheKey := fmt.Sprintf("cinova:rec:%s:%s", subjectID, country)

	// Try cache first
	if cached, err := h.redis.GetCachedRecommendations(r.Context(), subjectID, country); err == nil && cached != nil {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cached)
		return
	}

	movies, err := h.repo.GetRecommendations(r.Context(), subjectID, country, limit)
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("GetRecommendations")
		writeError(w, "internal_error", "failed to fetch recommendations", http.StatusInternalServerError)
		return
	}

	// Fall back to trending if no personalized results
	source := "personalized"
	if len(movies) == 0 {
		source = "trending"
		movies, err = h.repo.GetTrending(r.Context(), country, limit)
		if err != nil {
			log.Error().Err(err).Ctx(r.Context()).Msg("GetRecommendations fallback to trending")
			writeError(w, "internal_error", "failed to fetch recommendations", http.StatusInternalServerError)
			return
		}
	}

	response := map[string]interface{}{
		"results": movies,
		"source":  source,
		"country": country,
		"total":   len(movies),
	}

	// Cache the result
	if data, err := json.Marshal(response); err == nil {
		if err := h.redis.Set(r.Context(), cacheKey, string(data), recCacheTTL); err != nil {
			log.Warn().Err(err).Ctx(r.Context()).Msg("failed to cache recommendations")
		}
	}

	w.Header().Set("X-Cache", "MISS")
	writeJSON(w, http.StatusOK, response)
}
