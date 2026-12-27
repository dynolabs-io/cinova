package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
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
	GetSimilar(ctx context.Context, mediaType string, seedID int64, ownerID, country string, limit int) ([]graph.SimilarMovie, error)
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
	cacheKey := fmt.Sprintf("cinova:rec:%s:%s:%d", subjectID, country, limit)

	// Try cache first
	if cached, err := h.redis.Get(r.Context(), cacheKey); err == nil && cached != "" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(cached))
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

// GetSimilar handles GET /api/v1/movie/{id}/similar and /api/v1/tv/{id}/similar?country=US&limit=20
// Films like this film, or shows like this show, without those the caller rated, saved or dismissed.
func (h *RecommendHandler) GetSimilar(mediaType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeError(w, "bad_request", "invalid id", http.StatusBadRequest)
			return
		}
		country := r.URL.Query().Get("country")
		if country == "" {
			country = "US"
		}
		_, limit := pageOf(r)
		ownerID, _ := ownerInfo(r)

		similar, err := h.repo.GetSimilar(r.Context(), mediaType, id, ownerID, country, limit)
		if err != nil {
			log.Error().Err(err).Ctx(r.Context()).Int64("id", id).Msg("GetSimilar")
			writeError(w, "internal_error", "failed to fetch similar titles", http.StatusInternalServerError)
			return
		}
		titles := make([]models.Movie, len(similar))
		for i, s := range similar {
			titles[i] = s.Movie
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"results": titles,
			"country": country,
			"total":   len(titles),
		})
	}
}
