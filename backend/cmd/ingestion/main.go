package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"golang.org/x/time/rate"

	"github.com/dynolabs-io/cinova/backend/internal/axon"
	"github.com/dynolabs-io/cinova/backend/internal/config"
	"github.com/dynolabs-io/cinova/backend/internal/enrichment"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/notify"
	"github.com/dynolabs-io/cinova/backend/internal/scoring"
	"github.com/dynolabs-io/cinova/backend/internal/store"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
	"github.com/dynolabs-io/cinova/backend/internal/youtube"
)

const (
	workers        = 3    // concurrent TMDB fetch workers
	tmdbRatePerSec = 4    // 4 req/s = 40 req/10s (TMDB free tier limit)
	logEvery       = 1000 // progress log interval
	qualityEvery   = 100  // run quality check every N items
	qualitySample  = 10   // number of records to sample per check
	qualityMinPass = 0.70 // minimum pass rate — below this logs ERROR
)

func main() {
	mode           := flag.String("mode", "delta", "ingestion mode: full, delta, enrich-only, score-recompute, vertical-trailers, notify, copy-users, restore-users, or worker")
	restart        := flag.Bool("restart", false, "full mode: load everything again instead of going on with an interrupted load")
	copyTime       := flag.String("copy", "", "time of the copy for restore-users mode, for example 2026-12-23T01:00:00Z. Without it the available ones are listed")
	mediaType      := flag.String("media-type", "all", "media type: movie, tvshow, or all")
	country        := flag.String("country", "US", "ISO 3166-1 alpha-2 country code for streaming providers")
	minVotes       := flag.Int("min-votes", 100, "minimum vote_count to include (quality filter)")
	minPopularity  := flag.Float64("min-popularity", 5.0, "minimum TMDB popularity to include from bulk export (0=all)")
	batchSize      := flag.Int("batch-size", 50, "number of items to process per batch in vertical-trailers mode")
	flag.Parse()

	// Worker mode connects to Temporal and runs as a long-lived worker process.
	// It does not need the full API config (no Postgres/Redis/JWT).
	if *mode == "worker" {
		runWorker()
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatal().Err(err).Msg("failed to load config")
	}

	level, err := zerolog.ParseLevel(cfg.LogLevel)
	if err != nil {
		level = zerolog.InfoLevel
	}
	zerolog.SetGlobalLevel(level)
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: time.RFC3339})

	ctx := context.Background()

	neo, err := graph.NewDriver(cfg.Neo4jURI, cfg.Neo4jUser, cfg.Neo4jPassword)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to connect to neo4j")
	}
	defer neo.Close(ctx)

	if err := neo.EnsureSchema(ctx); err != nil {
		log.Fatal().Err(err).Msg("failed to ensure neo4j schema")
	}

	tmdbClient   := tmdb.NewClient(cfg.TMDBAPIKey)
	movieRepo    := graph.NewMovieRepository(neo)
	wikiClient   := wikidata.NewClient()

	log.Info().Str("mode", *mode).Str("media_type", *mediaType).Str("country", *country).Int("min_votes", *minVotes).Float64("min_popularity", *minPopularity).Msg("starting ingestion")

	// Rate limiter shared across all workers
	limiter := rate.NewLimiter(rate.Limit(tmdbRatePerSec), tmdbRatePerSec)

	var failed []error // a failure with movies does not keep TV shows from being done
	switch *mode {
	case "full":
		// The texts are the work of enrich-only: one job at a time asks the model
		loads := []string{}
		load := func(mediaType string) string {
			loads = append(loads, fmt.Sprintf("%s %s, votes %d, popularity %g", mediaType, *country, *minVotes, *minPopularity))
			return loads[len(loads)-1]
		}
		if *mediaType == "movie" || *mediaType == "all" {
			failed = append(failed, runFullIngestion(ctx, tmdbClient, movieRepo, wikiClient, *country, *minVotes, *minPopularity, limiter, load("movie"), *restart))
		}
		if *mediaType == "tvshow" || *mediaType == "all" {
			failed = append(failed, runFullTVIngestion(ctx, tmdbClient, wikiClient, movieRepo, *country, *minVotes, *minPopularity, limiter, load("tv"), *restart))
		}
		if errors.Join(failed...) == nil {
			failed = append(failed, movieRepo.ForgetLoads(ctx, loads))
		}
	case "delta":
		if *mediaType == "movie" || *mediaType == "all" {
			failed = append(failed, runDeltaIngestion(ctx, tmdbClient, movieRepo, wikiClient, *country, limiter))
		}
		if *mediaType == "tvshow" || *mediaType == "all" {
			failed = append(failed, runDeltaTVIngestion(ctx, tmdbClient, wikiClient, movieRepo, *country, limiter))
		}
	case "enrich-only":
		enrichClient := enrichment.NewClient(cfg.AxonURL, cfg.AxonAPIKey, cfg.EnrichmentModel, axon.NewTransport(1, enrichment.CallLimit, idleModel(ctx, cfg.RedisURL)))
		if *mediaType == "movie" || *mediaType == "all" {
			failed = append(failed, runEnrichOnly(ctx, enrichClient, movieRepo))
		}
		if *mediaType == "tvshow" || *mediaType == "all" {
			failed = append(failed, runEnrichOnlyTV(ctx, enrichClient, movieRepo))
		}
	case "plot-recovery":
		runPlotRecovery(ctx, wikiClient, movieRepo)
	case "assess":
		runAssessment(ctx, movieRepo)
	case "score-recompute":
		log.Info().Msg("recomputing CinovaScores using actual award + prestige data")
		if err := runScoreRecompute(ctx, movieRepo); err != nil {
			log.Fatal().Err(err).Msg("score recompute failed")
		}
	case "vertical-trailers":
		runVerticalTrailerIngestion(ctx, movieRepo, cfg.YouTubeAPIKey, *batchSize)
	case "notify":
		if err := runNotify(ctx, openPostgres(ctx, cfg), cfg, tmdbClient, movieRepo, limiter); err != nil {
			log.Fatal().Err(err).Msg("notification run finished with errors")
		}
	case "copy-users":
		failed = append(failed, runCopyUsers(ctx, openPostgres(ctx, cfg), movieRepo))
	case "restore-users":
		if err := runRestoreUsers(ctx, openPostgres(ctx, cfg), movieRepo, tmdbClient, wikiClient, *country, *copyTime, limiter); err != nil {
			log.Fatal().Err(err).Msg("restore of the user data finished with errors")
		}
	default:
		log.Fatal().Str("mode", *mode).Msg("unknown mode; use full, delta, enrich-only, plot-recovery, assess, score-recompute, vertical-trailers, notify, copy-users, restore-users, or worker")
	}

	stopOn(errors.Join(failed...))
	log.Info().Msg("ingestion complete")
}

// exitFinal tells whoever started the run that repeating it at once does not help.
const exitFinal = 3

// stopOn ends the process when a mode failed, so that its job shows as failed.
func stopOn(err error) {
	if err == nil {
		return
	}
	log.WithLevel(zerolog.FatalLevel).Err(err).Msg("ingestion stopped")
	if errors.As(err, &finalError{}) {
		os.Exit(exitFinal)
	}
	os.Exit(1)
}

// idleModel lets batch work wait while somebody uses the chat or the search. Without the
// cache nobody can say, and the work goes on.
func idleModel(ctx context.Context, redisURL string) func(context.Context) {
	rdb, err := store.NewRedisStore(ctx, redisURL)
	if err != nil {
		log.Warn().Err(err).Msg("no cache: batch work does not wait for the chat")
		return nil
	}
	return func(ctx context.Context) {
		if err := rdb.WaitForIdleModel(ctx); err != nil {
			log.Warn().Err(err).Msg("could not wait for the chat")
		}
	}
}

// openPostgres is for the modes that need Postgres. The process ends with the mode, which
// closes the connections.
func openPostgres(ctx context.Context, cfg *config.Config) *store.PostgresStore {
	pg, err := store.NewPostgresStore(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to connect to postgres")
	}
	return pg
}

// runNotify sends push notifications.
func runNotify(ctx context.Context, pg *store.PostgresStore, cfg *config.Config, tmdbClient *tmdb.Client, repo *graph.MovieRepository, limiter *rate.Limiter) error {
	runner := notify.Runner{
		Store:     pg,
		Graph:     repo,
		Providers: tmdbClient,
		Sender:    notify.NewExpoClient(cfg.ExpoAccessToken),
		Limiter:   limiter,
	}
	return runner.Run(ctx)
}

// ── Full Movie Ingestion ───────────────────────────────────────────────────────

func runFullIngestion(ctx context.Context, tmdbClient *tmdb.Client, repo *graph.MovieRepository, wikiClient *wikidata.Client, country string, minVotes int, minPopularity float64, limiter *rate.Limiter, load string, restart bool) error {
	log.Info().Float64("min_popularity", minPopularity).Msg("fetching bulk movie ID export from TMDB")

	ids, err := tmdbClient.GetBulkMovieIDs(ctx, minPopularity)
	if err != nil {
		return fmt.Errorf("fetch bulk movie IDs: %w", err)
	}

	log.Info().Int("total_ids", len(ids)).Int("min_votes", minVotes).Msg("bulk ID export fetched")

	var (
		processed atomic.Int64
		skipped   atomic.Int64
		errors    atomic.Int64
		start     = time.Now()
	)

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	err = loadAll(ctx, repo, load, ids, restart, func(step []int) int {
		failedBefore := errors.Load()
		for _, id := range step {
			if ctx.Err() != nil {
				break
			}

		sem <- struct{}{}
		wg.Add(1)

		go func(movieID int) {
			defer func() { <-sem; wg.Done() }()

			if err := limiter.Wait(ctx); err != nil {
				return
			}

			movie, err := fetchMovie(ctx, tmdbClient, wikiClient, movieID, country)
			if isGone(err) {
				log.Info().Int("tmdb_id", movieID).Msg("TMDB no longer has this title")
				return
			}
			if err != nil {
				log.Error().Err(err).Int("tmdb_id", movieID).Msg("fetch failed")
				errors.Add(1)
				return
			}

			if int(movie.VoteCount) < minVotes {
				skipped.Add(1)
				return
			}

			if err := storeMovie(ctx, repo, movie); err != nil {
				log.Error().Err(err).Int64("tmdb_id", movie.TMDBID).Msg("upsert failed")
				errors.Add(1)
				return
			}

			n := processed.Add(1)
			if n%int64(logEvery) == 0 {
				log.Info().
					Int64("processed", n).
					Int64("skipped", skipped.Load()).
					Int64("errors", errors.Load()).
					Int("total", len(ids)).
					Str("elapsed", time.Since(start).Round(time.Second).String()).
					Msg("ingestion progress")
			}
			if n%int64(qualityEvery) == 0 {
				runQualityCheck(ctx, repo, "phase1-ingest", n)
			}
		}(id)
		}
		wg.Wait()
		return int(errors.Load() - failedBefore)
	})
	if err != nil {
		return err
	}

	// Final quality check after phase 1
	runQualityCheck(ctx, repo, "phase1-final", processed.Load())

	log.Info().
		Int64("processed", processed.Load()).
		Int64("skipped", skipped.Load()).
		Int64("errors", errors.Load()).
		Str("elapsed", time.Since(start).Round(time.Second).String()).
		Msg("phase 1 complete — all movies stored in Neo4j")

	// Wire Wikidata director influences
	runWikidataInfluences(ctx, repo, wikiClient)

	// Recompute prestige-informed CinovaScores
	log.Info().Msg("computing graph prestige scores")
	if err := repo.ComputeAndUpdatePageRank(ctx); err != nil {
		log.Warn().Err(err).Msg("PageRank computation failed (non-fatal)")
	} else {
		log.Info().Msg("graph prestige scores updated")
	}
	return nil
}

// ── Full TV Ingestion ──────────────────────────────────────────────────────────

func runFullTVIngestion(ctx context.Context, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, repo *graph.MovieRepository, country string, minVotes int, minPopularity float64, limiter *rate.Limiter, load string, restart bool) error {
	log.Info().Float64("min_popularity", minPopularity).Msg("fetching bulk TV show ID export from TMDB")

	ids, err := tmdbClient.GetBulkTVShowIDs(ctx, minPopularity)
	if err != nil {
		return fmt.Errorf("fetch bulk TV IDs: %w", err)
	}

	log.Info().Int("total_ids", len(ids)).Int("min_votes", minVotes).Msg("TV bulk ID export fetched")

	var (
		processed atomic.Int64
		skipped   atomic.Int64
		errors    atomic.Int64
		start     = time.Now()
	)

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	err = loadAll(ctx, repo, load, ids, restart, func(step []int) int {
		failedBefore := errors.Load()
		for _, id := range step {
			if ctx.Err() != nil {
				break
			}

		sem <- struct{}{}
		wg.Add(1)

		go func(showID int) {
			defer func() { <-sem; wg.Done() }()

			if err := limiter.Wait(ctx); err != nil {
				return
			}

			show, err := fetchTVShow(ctx, tmdbClient, wikiClient, showID, country)
			if isGone(err) {
				log.Info().Int("tmdb_id", showID).Msg("TMDB no longer has this title")
				return
			}
			if err != nil {
				log.Error().Err(err).Int("tmdb_id", showID).Msg("TV fetch failed")
				errors.Add(1)
				return
			}

			if int(show.VoteCount) < minVotes {
				skipped.Add(1)
				return
			}

			if err := repo.UpsertTVShow(ctx, show); err != nil {
				log.Error().Err(err).Int64("tmdb_id", show.TMDBID).Msg("TV upsert failed")
				errors.Add(1)
				return
			}

			n := processed.Add(1)
			if n%int64(logEvery) == 0 {
				log.Info().
					Int64("processed", n).
					Int64("skipped", skipped.Load()).
					Int64("errors", errors.Load()).
					Int("total", len(ids)).
					Str("elapsed", time.Since(start).Round(time.Second).String()).
					Msg("TV ingestion progress")
			}
		}(id)
		}
		wg.Wait()
		return int(errors.Load() - failedBefore)
	})
	if err != nil {
		return err
	}

	log.Info().
		Int64("processed", processed.Load()).
		Int64("skipped", skipped.Load()).
		Int64("errors", errors.Load()).
		Str("elapsed", time.Since(start).Round(time.Second).String()).
		Msg("phase 1 complete — all TV shows stored in Neo4j")
	return nil
}

// ── Delta Movie Ingestion ──────────────────────────────────────────────────────

func runDeltaIngestion(ctx context.Context, tmdbClient *tmdb.Client, repo *graph.MovieRepository, wikiClient *wikidata.Client, country string, limiter *rate.Limiter) error {
	log.Info().Msg("fetching trending movies (delta)")

	allIDs := make([]int, 0, 500)
	for page := 1; page <= 5; page++ {
		ids, err := tmdbClient.GetTrendingMovies(ctx, page)
		if err != nil {
			if page == 1 {
				return err
			}
			log.Error().Err(err).Int("page", page).Msg("failed to fetch trending page")
			break
		}
		allIDs = append(allIDs, ids...)
	}

	log.Info().Int("titles", len(allIDs)).Msg("delta IDs collected")

	var (
		processed atomic.Int64
		errors    atomic.Int64
		start     = time.Now()
	)

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	for _, id := range allIDs {
		select {
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		default:
		}

		sem <- struct{}{}
		wg.Add(1)

		go func(movieID int) {
			defer func() { <-sem; wg.Done() }()

			if err := limiter.Wait(ctx); err != nil {
				return
			}

			movie, err := fetchMovie(ctx, tmdbClient, wikiClient, movieID, country)
			if isGone(err) {
				log.Info().Int("tmdb_id", movieID).Msg("TMDB no longer has this title")
				return
			}
			if err != nil {
				log.Error().Err(err).Int("tmdb_id", movieID).Msg("fetch failed")
				errors.Add(1)
				return
			}

			if err := storeMovie(ctx, repo, movie); err != nil {
				log.Error().Err(err).Int64("tmdb_id", movie.TMDBID).Msg("upsert failed")
				errors.Add(1)
				return
			}

			processed.Add(1)
		}(id)
	}

	wg.Wait()

	log.Info().
		Int64("processed", processed.Load()).
		Int64("errors", errors.Load()).
		Str("elapsed", time.Since(start).Round(time.Second).String()).
		Msg("delta movie ingest complete")
	if n := int(errors.Load()); sourceDown(n, len(allIDs)) {
		return fmt.Errorf("%d of %d trending movies failed", n, len(allIDs))
	}
	return nil
}

// ── Delta TV Ingestion ─────────────────────────────────────────────────────────

func runDeltaTVIngestion(ctx context.Context, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, repo *graph.MovieRepository, country string, limiter *rate.Limiter) error {
	log.Info().Msg("fetching trending TV shows (delta)")

	allIDs := make([]int, 0, 500)
	for page := 1; page <= 5; page++ {
		ids, err := tmdbClient.GetTrendingTVShows(ctx, page)
		if err != nil {
			if page == 1 {
				return err
			}
			log.Error().Err(err).Int("page", page).Msg("failed to fetch trending TV page")
			break
		}
		allIDs = append(allIDs, ids...)
	}

	log.Info().Int("titles", len(allIDs)).Msg("delta TV IDs collected")

	var (
		processed atomic.Int64
		errors    atomic.Int64
		start     = time.Now()
	)

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	for _, id := range allIDs {
		select {
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		default:
		}

		sem <- struct{}{}
		wg.Add(1)

		go func(showID int) {
			defer func() { <-sem; wg.Done() }()

			if err := limiter.Wait(ctx); err != nil {
				return
			}

			show, err := fetchTVShow(ctx, tmdbClient, wikiClient, showID, country)
			if isGone(err) {
				log.Info().Int("tmdb_id", showID).Msg("TMDB no longer has this title")
				return
			}
			if err != nil {
				log.Error().Err(err).Int("tmdb_id", showID).Msg("TV fetch failed")
				errors.Add(1)
				return
			}

			if err := repo.UpsertTVShow(ctx, show); err != nil {
				log.Error().Err(err).Int64("tmdb_id", show.TMDBID).Msg("TV upsert failed")
				errors.Add(1)
				return
			}

			processed.Add(1)
		}(id)
	}

	wg.Wait()

	log.Info().
		Int64("processed", processed.Load()).
		Int64("errors", errors.Load()).
		Str("elapsed", time.Since(start).Round(time.Second).String()).
		Msg("delta TV ingest complete")
	if n := int(errors.Load()); sourceDown(n, len(allIDs)) {
		return fmt.Errorf("%d of %d trending TV shows failed", n, len(allIDs))
	}
	return nil
}

// ── Helpers ────────────────────────────────────────────────────────────────────

// fetchMovie fetches full TMDB movie details + providers + Wikidata enrichment,
// then computes a CinovaScore incorporating critic scores and awards when available.
func fetchMovie(ctx context.Context, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, id int, country string) (*models.Movie, error) {
	details, err := tmdbClient.GetMovieDetails(ctx, id)
	if err != nil {
		return nil, err
	}

	movie := details.ToModel()

	// Wikidata enrichment: awards, critic scores, Wikipedia plot
	params := scoring.ScoreParams{
		VoteAverage:   movie.VoteAverage,
		VoteCount:     int(movie.VoteCount),
		CriticScore:   -1,  // unknown until Wikidata confirms
		AwardScore:    0.5, // neutral until Wikidata confirms
		GraphPrestige: 0,   // set later by ComputeAndUpdatePageRank
		Budget:        movie.Budget,
		Revenue:       movie.Revenue,
	}

	if movie.WikidataID != "" {
		enrichCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		enrichData, enrichErr := wikiClient.GetMovieEnrichment(enrichCtx, movie.WikidataID)
		cancel()
		if enrichErr != nil {
			log.Warn().Err(enrichErr).Int("tmdb_id", id).Msg("no critics and awards from Wikidata, the score is without them until the next load")
		}

		if enrichErr == nil && enrichData != nil {
			movie.Awards = enrichData.Awards
			movie.IMDbScore = displayScore(enrichData.IMDbScore, 10, 1)
			movie.RTScore = displayScore(enrichData.RTScore, 100, 0)
			movie.MetacriticScore = displayScore(enrichData.MetaScore, 100, 0)
			params.AwardScore = scoring.ComputeAwardScore(enrichData.Awards)

			// Blend available critic signals
			var criticSignals []float64
			if enrichData.RTScore >= 0 {
				criticSignals = append(criticSignals, enrichData.RTScore)
			}
			if enrichData.MetaScore >= 0 {
				criticSignals = append(criticSignals, enrichData.MetaScore)
			}
			if enrichData.IMDbScore >= 0 {
				criticSignals = append(criticSignals, enrichData.IMDbScore)
			}
			if len(criticSignals) > 0 {
				sum := 0.0
				for _, s := range criticSignals {
					sum += s
				}
				params.CriticScore = sum / float64(len(criticSignals))
			}
		}

		// Wikipedia plot — retry once on timeout
		var plot string
		for attempt := 0; attempt < 2; attempt++ {
			plotCtx, plotCancel := context.WithTimeout(ctx, 30*time.Second)
			var plotErr error
			plot, plotErr = wikiClient.GetWikipediaPlot(plotCtx, movie.WikidataID)
			plotCancel()
			if plotErr == nil {
				break
			}
		}
		if plot != "" {
			movie.PlotSummary = plot
		}
	}

	movie.CinovaScore = scoring.ComputeFullScore(params, scoring.DefaultWeights())

	// Extract watch providers from already-fetched details — no extra API call needed.
	movie.Providers = details.ProvidersForCountry(country)

	return movie, nil
}

// displayScore converts a Wikidata score (0–1, negative when absent) to its usual
// scale, for example 0.87 to IMDb's 8.7. It returns nil when there is no score.
func displayScore(score, scale float64, decimals int) *float64 {
	if score < 0 {
		return nil
	}
	pow := math.Pow(10, float64(decimals))
	v := math.Round(score*scale*pow) / pow
	return &v
}

// fetchTVShow fetches full TMDB TV show details + providers + Wikidata enrichment,
// then computes CinovaScore.
func fetchTVShow(ctx context.Context, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, id int, country string) (*models.TVShow, error) {
	details, err := tmdbClient.GetTVShowDetails(ctx, id)
	if err != nil {
		return nil, err
	}

	show := details.ToModel()

	params := scoring.ScoreParams{
		VoteAverage:   show.VoteAverage,
		VoteCount:     int(show.VoteCount),
		CriticScore:   -1,
		AwardScore:    0.5,
		GraphPrestige: 0,
	}

	if show.WikidataID != "" {
		enrichCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		enrichData, enrichErr := wikiClient.GetMovieEnrichment(enrichCtx, show.WikidataID)
		cancel()
		if enrichErr != nil {
			log.Warn().Err(enrichErr).Int("tmdb_id", id).Msg("no critics from Wikidata, the score is without them until the next load")
		}

		if enrichErr == nil && enrichData != nil {
			var criticSignals []float64
			if enrichData.RTScore >= 0 {
				criticSignals = append(criticSignals, enrichData.RTScore)
			}
			if enrichData.MetaScore >= 0 {
				criticSignals = append(criticSignals, enrichData.MetaScore)
			}
			if enrichData.IMDbScore >= 0 {
				criticSignals = append(criticSignals, enrichData.IMDbScore)
			}
			if len(criticSignals) > 0 {
				sum := 0.0
				for _, s := range criticSignals {
					sum += s
				}
				params.CriticScore = sum / float64(len(criticSignals))
			}
		}

		// Wikipedia plot — retry once on timeout
		var tvPlot string
		var tvPlotErr error
		for attempt := 0; attempt < 2; attempt++ {
			plotCtx, plotCancel := context.WithTimeout(ctx, 30*time.Second)
			tvPlot, tvPlotErr = wikiClient.GetWikipediaPlot(plotCtx, show.WikidataID)
			plotCancel()
			if tvPlotErr == nil {
				break
			}
		}
		if tvPlot != "" {
			show.PlotSummary = tvPlot
		}
	}

	show.CinovaScore = scoring.ComputeFullScore(params, scoring.DefaultWeights())

	// Extract watch providers from already-fetched details — no extra API call.
	show.Providers = details.ProvidersForCountry(country)

	return show, nil
}

// runWikidataInfluences fetches all director influence pairs from Wikidata and
// upserts INFLUENCED_BY relationships in Neo4j. Called once after full ingestion.
func runWikidataInfluences(ctx context.Context, repo *graph.MovieRepository, wikiClient *wikidata.Client) {
	log.Info().Msg("fetching director influence graph from Wikidata")

	influences, err := wikiClient.GetDirectorInfluencesWithLabels(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("Wikidata influence fetch failed (non-fatal)")
		return
	}

	log.Info().Int("pairs", len(influences)).Msg("Wikidata influences fetched")

	upserted := 0
	for _, inf := range influences {
		if err := repo.UpsertInfluenceRelationship(ctx, inf.DirectorName, inf.InfluencerName); err != nil {
			log.Debug().Err(err).Str("director", inf.DirectorName).Msg("upsert influence failed")
			continue
		}
		upserted++
	}

	log.Info().Int("upserted", upserted).Msg("Wikidata influence graph wired")
}

// ── Enrich-Only Mode ───────────────────────────────────────────────────────────

// runEnrichOnly enriches the movies without cinova_synopsis.
func runEnrichOnly(ctx context.Context, enrichClient *enrichment.Client, repo *graph.MovieRepository) error {
	var unanswered []int64
	err := enrichAll(ctx, "movie", func(triedBefore time.Time, size int) (int, int, error) {
		movies, err := repo.GetMoviesWithoutSynopsis(ctx, triedBefore, size)
		if err != nil || len(movies) == 0 {
			return 0, 0, err
		}
		ids := make([]int64, 0, len(movies))
		for _, m := range movies {
			ids = append(ids, m.TMDBID)
		}
		stored, err := enrichClient.ProcessMovieBatch(ctx, movies, repo)
		if triedBefore.IsZero() && errors.Is(err, enrichment.ErrNoAnswer) {
			unanswered = append(unanswered, ids...)
		}
		return len(movies), stored, errors.Join(err, repo.MarkEnrichmentTried(ctx, "Movie", ids, time.Now()))
	})
	runQualityCheck(ctx, repo, "phase2-final", 0)
	return forgetTries(ctx, repo, "Movie", unanswered, err)
}

// runEnrichOnlyTV is the TV show counterpart of runEnrichOnly.
func runEnrichOnlyTV(ctx context.Context, enrichClient *enrichment.Client, repo *graph.MovieRepository) error {
	var unanswered []int64
	err := enrichAll(ctx, "tv", func(triedBefore time.Time, size int) (int, int, error) {
		shows, err := repo.GetTVShowsWithoutSynopsis(ctx, triedBefore, size)
		if err != nil || len(shows) == 0 {
			return 0, 0, err
		}
		ids := make([]int64, 0, len(shows))
		for _, s := range shows {
			ids = append(ids, s.TMDBID)
		}
		stored, err := enrichClient.ProcessTVBatch(ctx, shows, repo)
		if triedBefore.IsZero() && errors.Is(err, enrichment.ErrNoAnswer) {
			unanswered = append(unanswered, ids...)
		}
		return len(shows), stored, errors.Join(err, repo.MarkEnrichmentTried(ctx, "TVShow", ids, time.Now()))
	})
	return forgetTries(ctx, repo, "TVShow", unanswered, err)
}

// runPlotRecovery fetches Wikipedia plot summaries for Movie nodes that have a
// wikidata_id but no plot_summary. Processes in popularity order.
func runPlotRecovery(ctx context.Context, wikiClient *wikidata.Client, repo *graph.MovieRepository) {
	const batchSize = 50
	log.Info().Msg("starting plot-recovery pass")

	var (
		total       int
		skipped     int
		start       = time.Now()
	)

	for {
		movies, err := repo.GetMoviesWithoutPlot(ctx, batchSize)
		if err != nil {
			log.Error().Err(err).Msg("GetMoviesWithoutPlot failed")
			return
		}
		if len(movies) == 0 {
			break
		}

		for _, m := range movies {
			if m.WikidataID == "" {
				skipped++
				continue
			}

			plotCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			plot, plotErr := wikiClient.GetWikipediaPlot(plotCtx, m.WikidataID)
			cancel()

			if plotErr != nil || plot == "" {
				// Mark as attempted with a sentinel so we don't retry forever
				_ = repo.UpdateMoviePlotSummary(ctx, m.TMDBID, "__no_plot__")
				skipped++
				log.Debug().Int64("tmdb_id", m.TMDBID).Str("wikidata_id", m.WikidataID).Err(plotErr).Msg("no plot found")
				continue
			}

			if err := repo.UpdateMoviePlotSummary(ctx, m.TMDBID, plot); err != nil {
				log.Warn().Err(err).Int64("tmdb_id", m.TMDBID).Msg("UpdateMoviePlotSummary failed")
				continue
			}
			total++
			log.Debug().Int64("tmdb_id", m.TMDBID).Str("title", m.Title).Int("chars", len(plot)).Msg("plot saved")
		}

		log.Info().Int("saved", total).Int("skipped", skipped).Str("elapsed", time.Since(start).Round(time.Second).String()).Msg("plot-recovery progress")

		select {
		case <-ctx.Done():
			return
		default:
		}
	}

	log.Info().Int("total", total).Int("skipped", skipped).Str("elapsed", time.Since(start).Round(time.Second).String()).Msg("plot-recovery complete")
}

// runAssessment is an independent quality assessor for fully-enriched nodes.
// It only evaluates nodes where cinova_synopsis is populated (both phase 1 and
// phase 2 complete), giving a true picture of end-to-end data quality.
// Run with: --mode assess
func runAssessment(ctx context.Context, repo *graph.MovieRepository) {
	const sampleSize = 100

	pct := func(n, total int) string {
		if total == 0 { return "n/a" }
		return fmt.Sprintf("%.1f%%", 100.0*float64(total-n)/float64(total))
	}
	bar := func(rate float64) string {
		filled := int(rate * 20)
		b := ""
		for i := 0; i < 20; i++ {
			if i < filled { b += "█" } else { b += "░" }
		}
		return b
	}

	// ── Movies ────────────────────────────────────────────────────────────────
	mRep, err := repo.AssessEnrichedMovies(ctx, sampleSize)
	if err != nil {
		log.Error().Err(err).Msg("assessment: movies failed")
	} else {
		log.Info().
			Int("total_enriched", mRep.TotalEnriched).
			Int("sampled", mRep.Sampled).
			Str("pass_phase1_metadata", fmt.Sprintf("%.1f%%", mRep.PassRatePhase1*100)).
			Str("pass_phase2_enrichment", fmt.Sprintf("%.1f%%", mRep.PassRatePhase2*100)).
			Str("pass_content_quality", fmt.Sprintf("%.1f%%", mRep.PassRateContent*100)).
			Str("pass_overall", fmt.Sprintf("%.1f%%", mRep.PassRateOverall*100)).
			Msg("ASSESSMENT: movies")

		fmt.Printf("\n╔══════════════════════════════════════════════════════════════╗\n")
		fmt.Printf("║  MOVIE QUALITY ASSESSMENT  (enriched nodes only)             ║\n")
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  Total enriched: %-8d  Sampled: %-8d               ║\n", mRep.TotalEnriched, mRep.Sampled)
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  Phase 1 — Metadata                                          ║\n")
		fmt.Printf("║    title          %s / %d         ║\n", pct(mRep.MissingTitle, mRep.Sampled), mRep.Sampled)
		fmt.Printf("║    overview       %s / %d         ║\n", pct(mRep.MissingOverview, mRep.Sampled), mRep.Sampled)
		fmt.Printf("║    cinova_score   %s / %d         ║\n", pct(mRep.ZeroCinovaScore, mRep.Sampled), mRep.Sampled)
		fmt.Printf("║    providers (US) %s / %d         ║\n", pct(mRep.MissingProviders, mRep.Sampled), mRep.Sampled)
		fmt.Printf("║    plot_summary   %s / %d  (wikidata-linked only) ║\n", pct(mRep.MissingPlot, mRep.Sampled), mRep.Sampled)
		fmt.Printf("║  Phase 1 pass rate:  %s  %.1f%%               ║\n", bar(mRep.PassRatePhase1), mRep.PassRatePhase1*100)
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  Phase 2 — Enrichment                                        ║\n")
		fmt.Printf("║    editorial      %s / %d         ║\n", pct(mRep.MissingEditorial, mRep.Sampled), mRep.Sampled)
		fmt.Printf("║    themes         %s / %d         ║\n", pct(mRep.MissingThemes, mRep.Sampled), mRep.Sampled)
		fmt.Printf("║    moods          %s / %d         ║\n", pct(mRep.MissingMoods, mRep.Sampled), mRep.Sampled)
		fmt.Printf("║  Phase 2 pass rate:  %s  %.1f%%               ║\n", bar(mRep.PassRatePhase2), mRep.PassRatePhase2*100)
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  Content Quality                                              ║\n")
		fmt.Printf("║    editorial < 150w  %d / %d                           ║\n", mRep.EditorialTooShort, mRep.Sampled)
		fmt.Printf("║    editorial > 250w  %d / %d                           ║\n", mRep.EditorialTooLong, mRep.Sampled)
		fmt.Printf("║    synopsis < 3 sent %d / %d                           ║\n", mRep.SynopsisTooShort, mRep.Sampled)
		fmt.Printf("║  Content pass rate:  %s  %.1f%%               ║\n", bar(mRep.PassRateContent), mRep.PassRateContent*100)
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  OVERALL:  %s  %.1f%%                    ║\n", bar(mRep.PassRateOverall), mRep.PassRateOverall*100)
		fmt.Printf("╚══════════════════════════════════════════════════════════════╝\n\n")
	}

	// ── TV Shows ──────────────────────────────────────────────────────────────
	tvRep, err := repo.AssessEnrichedTVShows(ctx, sampleSize)
	if err != nil {
		log.Error().Err(err).Msg("assessment: tv shows failed")
	} else if tvRep.TotalEnriched == 0 {
		log.Info().Msg("ASSESSMENT: no enriched TV shows yet")
	} else {
		log.Info().
			Int("total_enriched", tvRep.TotalEnriched).
			Int("sampled", tvRep.Sampled).
			Str("pass_phase1_metadata", fmt.Sprintf("%.1f%%", tvRep.PassRatePhase1*100)).
			Str("pass_phase2_enrichment", fmt.Sprintf("%.1f%%", tvRep.PassRatePhase2*100)).
			Str("pass_content_quality", fmt.Sprintf("%.1f%%", tvRep.PassRateContent*100)).
			Str("pass_overall", fmt.Sprintf("%.1f%%", tvRep.PassRateOverall*100)).
			Msg("ASSESSMENT: tv shows")

		fmt.Printf("\n╔══════════════════════════════════════════════════════════════╗\n")
		fmt.Printf("║  TV SHOW QUALITY ASSESSMENT  (enriched nodes only)           ║\n")
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  Total enriched: %-8d  Sampled: %-8d               ║\n", tvRep.TotalEnriched, tvRep.Sampled)
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  Phase 1 — Metadata                                          ║\n")
		fmt.Printf("║    title          %s / %d         ║\n", pct(tvRep.MissingTitle, tvRep.Sampled), tvRep.Sampled)
		fmt.Printf("║    overview       %s / %d         ║\n", pct(tvRep.MissingOverview, tvRep.Sampled), tvRep.Sampled)
		fmt.Printf("║    cinova_score   %s / %d         ║\n", pct(tvRep.ZeroCinovaScore, tvRep.Sampled), tvRep.Sampled)
		fmt.Printf("║    providers (US) %s / %d         ║\n", pct(tvRep.MissingProviders, tvRep.Sampled), tvRep.Sampled)
		fmt.Printf("║    plot_summary   %s / %d  (wikidata-linked only) ║\n", pct(tvRep.MissingPlot, tvRep.Sampled), tvRep.Sampled)
		fmt.Printf("║  Phase 1 pass rate:  %s  %.1f%%               ║\n", bar(tvRep.PassRatePhase1), tvRep.PassRatePhase1*100)
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  Phase 2 — Enrichment                                        ║\n")
		fmt.Printf("║    editorial      %s / %d         ║\n", pct(tvRep.MissingEditorial, tvRep.Sampled), tvRep.Sampled)
		fmt.Printf("║    themes         %s / %d         ║\n", pct(tvRep.MissingThemes, tvRep.Sampled), tvRep.Sampled)
		fmt.Printf("║    moods          %s / %d         ║\n", pct(tvRep.MissingMoods, tvRep.Sampled), tvRep.Sampled)
		fmt.Printf("║  Phase 2 pass rate:  %s  %.1f%%               ║\n", bar(tvRep.PassRatePhase2), tvRep.PassRatePhase2*100)
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  Content Quality                                              ║\n")
		fmt.Printf("║    editorial < 150w  %d / %d                           ║\n", tvRep.EditorialTooShort, tvRep.Sampled)
		fmt.Printf("║    editorial > 250w  %d / %d                           ║\n", tvRep.EditorialTooLong, tvRep.Sampled)
		fmt.Printf("║    synopsis < 3 sent %d / %d                           ║\n", tvRep.SynopsisTooShort, tvRep.Sampled)
		fmt.Printf("║  Content pass rate:  %s  %.1f%%               ║\n", bar(tvRep.PassRateContent), tvRep.PassRateContent*100)
		fmt.Printf("╠══════════════════════════════════════════════════════════════╣\n")
		fmt.Printf("║  OVERALL:  %s  %.1f%%                    ║\n", bar(tvRep.PassRateOverall), tvRep.PassRateOverall*100)
		fmt.Printf("╚══════════════════════════════════════════════════════════════╝\n\n")
	}
}

// runQualityCheck samples recently ingested Movie nodes and logs a structured
// quality report. Called every qualityEvery items during ingest and enrich phases.
// Returns false if pass rate is below qualityMinPass (caller should log ERROR).
func runQualityCheck(ctx context.Context, repo *graph.MovieRepository, phase string, n int64) bool {
	rep, err := repo.SampleQuality(ctx, qualitySample)
	if err != nil {
		log.Warn().Err(err).Str("phase", phase).Msg("quality check failed")
		return true // non-fatal
	}
	if rep.Sampled == 0 {
		return true
	}

	event := log.Info()
	if rep.PassRate < qualityMinPass {
		event = log.Error()
	}

	event.
		Str("phase", phase).
		Int64("at_n", n).
		Int("sampled", rep.Sampled).
		Float64("pass_rate", rep.PassRate).
		Int("missing_title", rep.MissingTitle).
		Int("missing_overview", rep.MissingOverview).
		Int("zero_cinova_score", rep.ZeroCinovaScore).
		Int("missing_providers", rep.MissingProviders).
		Int("missing_plot", rep.MissingPlot).
		Int("missing_synopsis", rep.MissingSynopsis).
		Int("missing_editorial", rep.MissingEditorial).
		Int("missing_themes", rep.MissingThemes).
		Int("missing_moods", rep.MissingMoods).
		Msg("QUALITY CHECK")

	return rep.PassRate >= qualityMinPass
}

// ── Score Recompute ────────────────────────────────────────────────────────────

// runScoreRecompute fetches every Movie and TVShow in batches, computes the
// full CinovaScore using Go's scoring package (real AwardTier string matching,
// Bayesian audience signal, prestige normalisation), and writes it back.
// This fixes stale scores where awards arrived after the initial ingestion.
func runScoreRecompute(ctx context.Context, repo *graph.MovieRepository) error {
	const batchSize = 500

	maxSignal, err := repo.GetMaxRawGraphSignal(ctx)
	if err != nil || maxSignal <= 0 {
		log.Warn().Float64("max_signal", maxSignal).Msg("score-recompute: no graph signal yet, prestige will be zero")
	}

	weights := scoring.DefaultWeights()
	var total int64

	// Movies
	for skip := 0; ; skip += batchSize {
		items, err := repo.GetMoviesForScoreRecompute(ctx, skip, batchSize)
		if err != nil {
			return fmt.Errorf("GetMoviesForScoreRecompute skip=%d: %w", skip, err)
		}
		if len(items) == 0 {
			break
		}
		for _, item := range items {
			prestige := 0.0
			if maxSignal > 0 {
				prestige = item.RawGraphSignal / maxSignal
			}
			// If Wikidata not checked yet, use neutral award signal
			awardSig := 0.5
			if item.WikidataID != "" {
				awardSig = scoring.ComputeAwardScore(item.Awards)
			}
			score := scoring.ComputeFullScore(scoring.ScoreParams{
				VoteAverage:   item.VoteAverage,
				VoteCount:     item.VoteCount,
				CriticScore:   -1,
				AwardScore:    awardSig,
				GraphPrestige: prestige,
				Budget:        item.Budget,
				Revenue:       item.Revenue,
			}, weights)
			if err := repo.UpdateNodeScore(ctx, "Movie", item.TMDBID, score); err != nil {
				log.Warn().Err(err).Int64("tmdb_id", item.TMDBID).Msg("score-recompute: update failed")
			}
			total++
		}
		log.Info().Int("skip", skip).Int64("updated", total).Msg("score-recompute: movies progress")
	}

	// TV Shows
	for skip := 0; ; skip += batchSize {
		items, err := repo.GetTVShowsForScoreRecompute(ctx, skip, batchSize)
		if err != nil {
			return fmt.Errorf("GetTVShowsForScoreRecompute skip=%d: %w", skip, err)
		}
		if len(items) == 0 {
			break
		}
		for _, item := range items {
			prestige := 0.0
			if maxSignal > 0 {
				prestige = item.RawGraphSignal / maxSignal
			}
			awardSig := 0.5
			if item.WikidataID != "" {
				awardSig = scoring.ComputeAwardScore(item.Awards)
			}
			score := scoring.ComputeFullScore(scoring.ScoreParams{
				VoteAverage:   item.VoteAverage,
				VoteCount:     item.VoteCount,
				CriticScore:   -1,
				AwardScore:    awardSig,
				GraphPrestige: prestige,
			}, weights)
			if err := repo.UpdateNodeScore(ctx, "TVShow", item.TMDBID, score); err != nil {
				log.Warn().Err(err).Int64("tmdb_id", item.TMDBID).Msg("score-recompute: tv update failed")
			}
			total++
		}
		log.Info().Int("skip", skip).Int64("updated", total).Msg("score-recompute: tv shows progress")
	}

	log.Info().Int64("total_updated", total).Msg("score-recompute: complete")
	return nil
}

// ── Vertical Trailer Ingestion ─────────────────────────────────────────────────

func runVerticalTrailerIngestion(ctx context.Context, repo *graph.MovieRepository, youtubeAPIKey string, batchSize int) {
	finder := youtube.NewVerticalFinder(youtubeAPIKey)

	// YouTube Data API quota: search costs 100 units, videos costs 1 unit.
	// Daily quota is 10,000 units. With ~5 searches per movie, process max ~18 movies/day safely.
	// We use a rate limiter: 1 movie per 5 seconds to stay well within quota.
	limiter := rate.NewLimiter(rate.Every(5*time.Second), 1)

	var found, notFound, errCount int64

	for {
		movies, err := repo.GetMoviesWithoutVerticalTrailer(ctx, batchSize)
		if err != nil {
			log.Fatal().Err(err).Msg("GetMoviesWithoutVerticalTrailer failed")
		}
		if len(movies) == 0 {
			log.Info().Int64("found", found).Int64("not_found", notFound).Int64("errors", errCount).Msg("vertical trailer ingestion complete")
			return
		}

		for _, m := range movies {
			if err := limiter.Wait(ctx); err != nil {
				return
			}

			year := 0
			if len(m.ReleaseDate) >= 4 {
				fmt.Sscanf(m.ReleaseDate[:4], "%d", &year)
			}

			key, err := finder.FindVerticalTrailer(m.Title, year)
			if err != nil {
				if err == youtube.ErrQuotaExceeded {
					log.Warn().
						Int64("found", found).Int64("not_found", notFound).
						Msg("YouTube daily quota exhausted — stopping; remaining movies will be processed tomorrow")
					return // exit cleanly; do NOT mark remaining movies as NOT_FOUND
				}
				log.Error().Err(err).Str("title", m.Title).Msg("vertical trailer search failed")
				atomic.AddInt64(&errCount, 1)
				_ = repo.SetVerticalTrailerKey(ctx, int(m.TMDBID), "NOT_FOUND")
				continue
			}

			if key == "" {
				log.Debug().Str("title", m.Title).Int("year", year).Msg("no vertical trailer found")
				atomic.AddInt64(&notFound, 1)
				_ = repo.SetVerticalTrailerKey(ctx, int(m.TMDBID), "NOT_FOUND")
				continue
			}

			if err := repo.SetVerticalTrailerKey(ctx, int(m.TMDBID), key); err != nil {
				log.Error().Err(err).Str("title", m.Title).Str("key", key).Msg("failed to save vertical trailer key")
				atomic.AddInt64(&errCount, 1)
				continue
			}

			log.Info().Str("title", m.Title).Int("year", year).Str("key", key).Msg("vertical trailer found")
			atomic.AddInt64(&found, 1)
		}
	}
}
