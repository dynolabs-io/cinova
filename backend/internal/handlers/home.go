package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
)

const (
	homeCacheTTL      = 15 * time.Minute
	homeRowSize       = 20
	homeSeedRows      = 2  // "Because you liked" rows
	homeNamePool      = 10 // editorial theme and mood rows rotate through this many
	newReleaseMaxDays = 90
	releaseDateLayout = "2006-01-02"
)

// homeRepo is the part of the graph repository the home feed needs.
type homeRepo interface {
	GetNewReleases(ctx context.Context, country, since, until string, limit int) ([]models.Movie, error)
	GetAwardedMovies(ctx context.Context, country string, limit int) ([]graph.AwardedMovie, error)
	GetHomeSeeds(ctx context.Context, userID string, limit int) ([]graph.HomeSeed, error)
	GetSimilarMovies(ctx context.Context, seedID int64, userID, country string, limit int) ([]graph.SimilarMovie, error)
	GetTopNames(ctx context.Context, dimension, userID, country string, limit int) ([]string, error)
	GetDiscoverMosaic(ctx context.Context, country string, filter models.DiscoverFilter, limit, offset int) ([]models.Movie, error)
	GetDismissedIDs(ctx context.Context, userID string) (map[int64]bool, error)
}

// homeCache is the part of the Redis store the home feed needs.
type homeCache interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
}

// cachedNames keeps the names that are the same for everybody in a country for as long as the feed.
// They are counted in the whole catalogue, and also people with an account get them.
type cachedNames struct {
	homeRepo
	cache homeCache
}

func (c cachedNames) GetTopNames(ctx context.Context, dimension, userID, country string, limit int) ([]string, error) {
	if userID != "" {
		return c.homeRepo.GetTopNames(ctx, dimension, userID, country, limit)
	}
	var names []string
	key := fmt.Sprintf("cinova:home:names:%s:%s:%d", dimension, country, limit)
	if cached, err := c.cache.Get(ctx, key); err == nil && json.Unmarshal([]byte(cached), &names) == nil {
		return names, nil
	}
	names, err := c.homeRepo.GetTopNames(ctx, dimension, "", country, limit)
	if err != nil || len(names) == 0 { // before the first load there are none
		return names, err
	}
	data, err := json.Marshal(names)
	if err == nil {
		err = c.cache.Set(ctx, key, string(data), homeCacheTTL)
	}
	if err != nil {
		log.Warn().Err(err).Ctx(ctx).Msg("failed to cache the names for home")
	}
	return names, nil
}

// HomeHandler serves the home feed.
type HomeHandler struct {
	repo  homeRepo
	cache homeCache
}

// NewHomeHandler creates a new HomeHandler.
func NewHomeHandler(repo *graph.Repository, redis *store.RedisStore) *HomeHandler {
	return &HomeHandler{repo: repo, cache: redis}
}

// GetHome handles GET /api/v1/home?country=US.
// Signed-in users get rows built from what they liked and saved. Anonymous users
// get the same editorial rows for everyone in the country.
func (h *HomeHandler) GetHome(w http.ResponseWriter, r *http.Request) {
	country := r.URL.Query().Get("country")
	if country == "" {
		country = "US"
	}
	if !countryPattern.MatchString(country) {
		writeError(w, "bad_request", "country must be a two-letter code", http.StatusBadRequest)
		return
	}
	var userID string
	cacheKey := fmt.Sprintf("cinova:home:%s", country)
	if !auth.IsAnonymousFromCtx(r.Context()) {
		userID = auth.UserIDFromCtx(r.Context())
		// Under the recommendations prefix, so a new rating, save or dismissal clears it.
		cacheKey = fmt.Sprintf("cinova:rec:%s:home:%s", userID, country)
	}

	if cached, err := h.cache.Get(r.Context(), cacheKey); err == nil && cached != "" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Cache", "HIT")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(cached))
		return
	}

	feed, err := buildHomeFeed(r.Context(), cachedNames{h.repo, h.cache}, userID, country, time.Now().UTC())
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Str("country", country).Bool("personalized", userID != "").Msg("GetHome")
	}
	if feed == nil {
		writeError(w, "internal_error", "failed to build home feed", http.StatusInternalServerError)
		return
	}

	// A feed with rows missing is not cached, so they are back as soon as the query works. Neither
	// is one without any row: the films may still be loading
	if data, jsonErr := json.Marshal(feed); err == nil && jsonErr == nil && len(feed.Rows) > 0 {
		if err := h.cache.Set(r.Context(), cacheKey, string(data), homeCacheTTL); err != nil {
			log.Warn().Err(err).Ctx(r.Context()).Msg("failed to cache home feed")
		}
	}
	w.Header().Set("X-Cache", "MISS")
	writeJSON(w, http.StatusOK, feed)
}

// buildHomeFeed runs the row queries in parallel and returns the rows that have films.
// If a query fails, it returns what the others gave together with the error. If all
// rows fail, there is no feed.
func buildHomeFeed(ctx context.Context, repo homeRepo, userID, country string, now time.Time) (*models.HomeFeed, error) {
	var seeds []graph.HomeSeed
	var dismissed map[int64]bool
	var seedsErr, dismissedErr error
	if userID != "" {
		seeds, seedsErr = repo.GetHomeSeeds(ctx, userID, homeSeedRows)
		dismissed, dismissedErr = repo.GetDismissedIDs(ctx, userID)
	}

	builders := []func() (*models.HomeRow, error){
		func() (*models.HomeRow, error) { return newReleasesRow(ctx, repo, country, now) },
	}
	for _, seed := range seeds {
		builders = append(builders, func() (*models.HomeRow, error) { return similarRow(ctx, repo, seed, userID, country) })
	}
	for _, dimension := range []string{"provider", "theme", "mood"} {
		builders = append(builders, func() (*models.HomeRow, error) {
			return topNameRow(ctx, repo, dimension, userID, country, now)
		})
	}
	builders = append(builders, func() (*models.HomeRow, error) { return awardsRow(ctx, repo, country) })

	rows := make([]*models.HomeRow, len(builders))
	errs := make([]error, len(builders))
	var wg sync.WaitGroup
	for i, build := range builders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows[i], errs[i] = build()
		}()
	}
	wg.Wait()
	err := errors.Join(seedsErr, dismissedErr, errors.Join(errs...))
	if !slices.Contains(errs, nil) {
		return nil, err
	}

	feed := &models.HomeFeed{Personalized: userID != "", Country: country, Rows: []models.HomeRow{}}
	for _, row := range rows {
		if row == nil {
			continue
		}
		kept := row.Items[:0]
		for _, item := range row.Items {
			if !dismissed[item.TMDBID] {
				kept = append(kept, item)
			}
		}
		if row.Items = kept; len(kept) > 0 {
			feed.Rows = append(feed.Rows, *row)
		}
	}
	return feed, err
}

func newReleasesRow(ctx context.Context, repo homeRepo, country string, now time.Time) (*models.HomeRow, error) {
	since := now.AddDate(0, 0, -newReleaseMaxDays).Format(releaseDateLayout)
	movies, err := repo.GetNewReleases(ctx, country, since, now.Format(releaseDateLayout), homeRowSize)
	if err != nil {
		return nil, err
	}
	return &models.HomeRow{
		ID: "new_releases", Type: "new_releases", Title: "New releases",
		Items: homeItems(movies, func(m models.Movie) string {
			released, err := time.Parse(releaseDateLayout, m.ReleaseDate)
			if err != nil {
				return "Just released"
			}
			return "Released " + released.Format("2 January")
		}),
	}, nil
}

func similarRow(ctx context.Context, repo homeRepo, seed graph.HomeSeed, userID, country string) (*models.HomeRow, error) {
	similar, err := repo.GetSimilarMovies(ctx, seed.TMDBID, userID, country, homeRowSize)
	if err != nil {
		return nil, err
	}
	verb := "saved"
	if seed.Rated {
		verb = "liked"
	}
	row := &models.HomeRow{
		ID:    fmt.Sprintf("because_you_liked:%d", seed.TMDBID),
		Type:  "because_you_liked",
		Title: fmt.Sprintf("Because you %s %s", verb, seed.Title),
	}
	for _, m := range similar {
		// The link to the seed film is the reason here, not the film's own synopsis.
		reason := "Similar mood to " + seed.Title // nothing but moods in common
		if len(m.Shared) > 0 {
			reason = "Shares " + joinNames(m.Shared, 2) + " with " + seed.Title
		}
		row.Items = append(row.Items, models.HomeItem{Movie: m.Movie, Reason: reason})
	}
	return row, nil
}

// topNameRow builds the "Now on <provider>", theme and mood rows. For signed-in
// users it uses their most frequent name. Users without any history, and anonymous
// users, get an editorial one. Editorial themes and moods change daily.
func topNameRow(ctx context.Context, repo homeRepo, dimension, userID, country string, now time.Time) (*models.HomeRow, error) {
	var names []string
	var err error
	if userID != "" {
		if names, err = repo.GetTopNames(ctx, dimension, userID, country, 1); err != nil {
			return nil, err
		}
	}
	if len(names) == 0 {
		pool := homeNamePool
		if dimension == "provider" {
			pool = 1
		}
		if names, err = repo.GetTopNames(ctx, dimension, "", country, pool); err != nil || len(names) == 0 {
			return nil, err
		}
		names = names[now.YearDay()%len(names):]
	}
	name := names[0]

	row := &models.HomeRow{ID: dimension + ":" + name, Type: dimension}
	var fallback string
	switch dimension {
	case "provider":
		row.Title, row.Filter, fallback = "Now on "+name, &models.DiscoverFilter{Provider: name}, "Streaming on "+name
	case "theme":
		row.Title, row.Filter, fallback = "Films about "+name, &models.DiscoverFilter{Theme: name}, "Explores "+name
	case "mood":
		row.Title, row.Filter, fallback = "In the mood for something "+strings.ToLower(name), &models.DiscoverFilter{Mood: name}, "Mood: "+strings.ToLower(name)
	default:
		return nil, fmt.Errorf("home feed: unknown dimension %q", dimension)
	}
	movies, err := repo.GetDiscoverMosaic(ctx, country, *row.Filter, homeRowSize, 0)
	if err != nil {
		return nil, err
	}
	row.Items = homeItems(movies, func(models.Movie) string { return fallback })
	return row, nil
}

func awardsRow(ctx context.Context, repo homeRepo, country string) (*models.HomeRow, error) {
	movies, err := repo.GetAwardedMovies(ctx, country, homeRowSize)
	if err != nil {
		return nil, err
	}
	row := &models.HomeRow{ID: "awards", Type: "awards", Title: "Award season highlights"}
	for _, m := range movies {
		reason := "Award winner"
		if len(m.Awards) > 0 {
			reason = "Won " + m.Awards[0]
			if more := len(m.Awards) - 1; more > 0 {
				reason += fmt.Sprintf(" and %d more", more)
			}
		}
		row.Items = append(row.Items, models.HomeItem{Movie: m.Movie, Reason: reason})
	}
	return row, nil
}

// homeItems uses each film's AI-written synopsis as its reason. Films that are not
// enriched yet get the row's own reason.
func homeItems(movies []models.Movie, fallback func(models.Movie) string) []models.HomeItem {
	items := make([]models.HomeItem, len(movies))
	for i, m := range movies {
		reason := m.CinovaSynopsis
		if reason == "" {
			reason = fallback(m)
		}
		items[i] = models.HomeItem{Movie: m, Reason: reason}
	}
	return items
}

// joinNames joins at most max names: "a", "a and b".
func joinNames(names []string, max int) string {
	if len(names) > max {
		names = names[:max]
	}
	return strings.Join(names, " and ")
}
