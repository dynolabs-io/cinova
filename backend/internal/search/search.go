package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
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

	// Sonnet 4.6 for NL search — quality matters for user-facing queries
	searchModel = "claude-sonnet-4-6"

	maxQueryLen = 300
)

var countryCode = regexp.MustCompile(`^[A-Za-z]{2}$`)

// titleRepo finds films and shows.
type titleRepo interface {
	SearchTitles(ctx context.Context, f graph.SearchFilter, country string, limit int) ([]models.SearchResult, error)
}

// searchCache counts requests and keeps results for a while.
type searchCache interface {
	CheckRateLimit(ctx context.Context, sessionID string) (allowed bool, remaining int, err error)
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
func NewHandler(neo *graph.Driver, redis *store.RedisStore, cfg *config.Config) *Handler {
	return &Handler{
		titles: graph.NewMovieRepository(neo),
		redis:  redis,
		cfg:    cfg,
		client: &http.Client{
			Timeout: modelTimeout,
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
	Model          string         `json:"model"`
	Messages       []chatMessage  `json:"messages"`
	MaxTokens      int            `json:"max_tokens"`
	ResponseFormat responseFormat `json:"response_format"`
}

type responseFormat struct {
	Type string `json:"type"`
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

	sessionID := auth.SessionIDFromCtx(r.Context())

	// Check rate limit
	if sessionID != "" {
		allowed, remaining, err := h.redis.CheckRateLimit(r.Context(), sessionID)
		if err != nil {
			log.Warn().Err(err).Msg("rate limit check failed, allowing request")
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
		log.Warn().Err(err).Msg("search cache read failed")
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
		log.Error().Err(err).Str("query", q).Msg("axon translation failed, searching titles")
		filter = graph.SearchFilter{Title: q}
	} else {
		log.Info().Str("query", q).Interface("filter", filter).Msg("search filter")
	}

	results, err := h.titles.SearchTitles(r.Context(), filter, country, defaultLimit)
	if err != nil {
		log.Error().Err(err).Str("query", q).Msg("search query failed")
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

	// Results of the title search are not kept: the model may answer a minute later
	if understood {
		if err := h.redis.CacheSearchResults(r.Context(), q, country, response); err != nil {
			log.Warn().Err(err).Msg("failed to cache search results")
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "MISS")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Error().Err(err).Msg("write search response")
	}
}

// translateQuery lets the model turn a search request into a filter. The model answers in
// JSON but does not always keep to the form, so a wrong answer is asked for once more.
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
		Model: searchModel,
		Messages: []chatMessage{
			{Role: "system", Content: filterSystemPrompt},
			{Role: "user", Content: userContent},
		},
		MaxTokens:      512,
		ResponseFormat: responseFormat{Type: "json_object"},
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
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("axon returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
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
