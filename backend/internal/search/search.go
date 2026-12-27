package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
	"github.com/dynolabs-io/cinova/backend/internal/axon"
	"github.com/dynolabs-io/cinova/backend/internal/config"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

const (
	defaultLimit = 20

	// modelTimeout is for all questions to the model together. The app waits 15 seconds,
	// and the search in the titles needs some of them when the model is slow.
	modelTimeout = 10 * time.Second

	maxQueryLen = 300
)

var countryCode = regexp.MustCompile(`^[A-Za-z]{2}$`)

// titleRepo finds films and shows.
type titleRepo interface {
	SearchTitles(ctx context.Context, f graph.SearchFilter, country string, limit int) ([]models.SearchResult, error)
}

// searchCache counts requests and keeps results for a while.
type searchCache interface {
	CheckRateLimit(ctx context.Context, owner string) (allowed bool, remaining int, err error)
	GetCachedSearchResults(ctx context.Context, query, country string) ([]byte, error)
	CacheSearchResults(ctx context.Context, query, country string, results interface{}) error
}

// Handler handles natural-language search requests.
type Handler struct {
	titles titleRepo
	redis  searchCache
	cfg    *config.Config
	client *http.Client
}

// NewHandler creates a new search Handler.
func NewHandler(titles *graph.Repository, redis *store.RedisStore, cfg *config.Config, models http.RoundTripper) *Handler {
	return &Handler{
		titles: titles,
		redis:  redis,
		cfg:    cfg,
		client: &http.Client{
			Timeout:   modelTimeout,
			Transport: models,
		},
	}
}

// chatMessage is a single message in an OpenAI-compatible chat request.
type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// chatRequest is the OpenAI-compatible /v1/chat/completions request body.
type chatRequest struct {
	Model          string        `json:"model"`
	Messages       []chatMessage `json:"messages"`
	MaxTokens      int           `json:"max_tokens"`
	ResponseFormat *axon.Format  `json:"response_format"`
}

// chatResponse is the OpenAI-compatible /v1/chat/completions response.
type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

// SearchHandler handles GET /api/v1/search?q=&country=
func (h *Handler) SearchHandler(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	country := r.URL.Query().Get("country")
	if country == "" {
		country = "US"
	}
	if !countryCode.MatchString(country) {
		writeError(w, "invalid_request", "country must be a two-letter code", http.StatusBadRequest)
		return
	}
	country = strings.ToUpper(country)

	if q == "" {
		writeError(w, "invalid_request", "query parameter 'q' is required", http.StatusBadRequest)
		return
	}
	if utf8.RuneCountInString(q) > maxQueryLen {
		writeError(w, "invalid_request", fmt.Sprintf("query parameter 'q' is longer than %d characters", maxQueryLen), http.StatusBadRequest)
		return
	}

	// Check rate limit. The token of an account names no session.
	owner := auth.SessionIDFromCtx(r.Context())
	if !auth.IsAnonymousFromCtx(r.Context()) {
		owner = auth.UserIDFromCtx(r.Context())
	}
	if owner != "" {
		allowed, remaining, err := h.redis.CheckRateLimit(r.Context(), owner)
		if err != nil {
			log.Warn().Err(err).Ctx(r.Context()).Msg("rate limit check failed, allowing request")
		} else if !allowed {
			w.Header().Set("X-RateLimit-Remaining", "0")
			writeError(w, "rate_limited", "too many requests, please slow down", http.StatusTooManyRequests)
			return
		} else {
			w.Header().Set("X-RateLimit-Remaining", fmt.Sprintf("%d", remaining))
		}
	}

	// Check Redis cache
	cached, err := h.redis.GetCachedSearchResults(r.Context(), q, country)
	if err != nil {
		log.Warn().Err(err).Ctx(r.Context()).Msg("search cache read failed")
	}
	if cached != nil {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write(cached)
		return
	}

	filter, explanation, err := h.translateQuery(r.Context(), q, country)
	understood := err == nil
	if !understood {
		log.Error().Err(err).Ctx(r.Context()).Int("query_len", len(q)).Msg("axon translation failed, searching titles")
		filter = graph.SearchFilter{Title: q}
	} else {
		// Not the texts: they are what the person typed
		log.Info().Ctx(r.Context()).Int("query_len", len(q)).Str("media_type", filter.MediaType).Bool("title", filter.Title != "").
			Int("genres", len(filter.Genres)).Int("topics", len(filter.Topics)).
			Int("people", len(filter.People)).Int("providers", len(filter.Providers)).
			Bool("years", filter.MinYear+filter.MaxYear > 0).Msg("search filter")
	}

	results, err := h.titles.SearchTitles(r.Context(), filter, country, defaultLimit)
	if err == nil && len(results) == 0 && len(filter.Topics) > 0 {
		// The topics are the model's own words, and a title may not have any yet. What else the
		// person asked for still has to match, and topics alone leave nothing to search for.
		wider := filter
		wider.Topics = nil
		if !reflect.ValueOf(wider).IsZero() {
			explanation = "" // it speaks of the topics
			results, err = h.titles.SearchTitles(r.Context(), wider, country, defaultLimit)
		}
	}
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Int("query_len", len(q)).Msg("search query failed")
		writeError(w, "internal_error", "search failed", http.StatusInternalServerError)
		return
	}

	// Attach match reason from Axon's explanation
	if explanation != "" {
		for i := range results {
			if results[i].MatchReason == "" {
				results[i].MatchReason = explanation
			}
		}
	}

	response := map[string]interface{}{
		"results": results,
		"query":   q,
		"country": country,
		"total":   len(results),
	}

	// Results of the title search are not kept: the model may answer a minute later. Neither is an
	// empty answer: the films may still be loading
	if understood && len(results) > 0 {
		if err := h.redis.CacheSearchResults(r.Context(), q, country, response); err != nil {
			log.Warn().Err(err).Ctx(r.Context()).Msg("failed to cache search results")
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("write search response")
	}
}

// translateQuery lets the model turn a search request into a filter. An answer that makes no
// sense is asked for once more.
func (h *Handler) translateQuery(ctx context.Context, query, country string) (graph.SearchFilter, string, error) {
	ctx, cancel := context.WithTimeout(ctx, h.client.Timeout)
	defer cancel()
	var err error
	for range 2 {
		var content string
		if content, err = h.askModel(ctx, fmt.Sprintf("Request: %q\nCountry: %q", query, country)); err != nil {
			break
		}
		var filter graph.SearchFilter
		var explanation string
		if filter, explanation, err = parseFilter(content); err == nil {
			return filter, explanation, nil
		}
	}
	return graph.SearchFilter{}, "", err
}

// askModel calls Axon's /v1/chat/completions and returns the text of the answer.
func (h *Handler) askModel(ctx context.Context, userContent string) (string, error) {
	reqBody := chatRequest{
		Model: h.cfg.SearchModel,
		Messages: []chatMessage{
			{Role: "system", Content: filterSystemPrompt},
			{Role: "user", Content: userContent},
		},
		MaxTokens:      512,
		ResponseFormat: axon.JSON("filter", filterSchema),
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal chat request: %w", err)
	}

	endpoint, err := url.JoinPath(h.cfg.AxonURL, "/v1/chat/completions")
	if err != nil {
		return "", fmt.Errorf("build axon url: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build axon request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if h.cfg.AxonAPIKey != "" {
		req.Header.Set("Authorization", "Bearer "+h.cfg.AxonAPIKey)
	}

	resp, err := h.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("axon http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", axon.StatusError(resp)
	}

	var chatResp chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", fmt.Errorf("decode chat response: %w", err)
	}
	if len(chatResp.Choices) == 0 {
		return "", fmt.Errorf("empty choices in chat response")
	}

	return chatResp.Choices[0].Message.Content, nil
}

func writeError(w http.ResponseWriter, errCode, message string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(models.ErrorResponse{
		Error:   errCode,
		Message: message,
		Code:    status,
	})
}
