package handlers

import (
	"net/http"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/store"
)

// Costly limits how often one person sends a request that a provider is paid for. Without the cache
// nothing is counted, as at the search.
func Costly(redis *store.RedisStore, what string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ownerID, _ := ownerInfo(r)
			allowed, err := redis.CountCostly(r.Context(), what, ownerID)
			if err != nil {
				log.Warn().Err(err).Ctx(r.Context()).Str("what", what).Msg("count a costly request failed, allowing it")
			} else if !allowed {
				writeError(w, "rate_limited", "too many requests, please wait a few minutes", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
