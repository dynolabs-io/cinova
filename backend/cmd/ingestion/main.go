package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"strconv"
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
	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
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
	qualityMinPass = 0.73 // minimum pass rate — below this logs ERROR: 24 of 90 checks may fail, as 24 of 80 before the plot was one
)

func main() {
	mode           := flag.String("mode", "delta", "ingestion mode: full, delta, enrich-only, vertical-trailers, notify, or worker")
	restart        := flag.Bool("restart", false, "full mode: load everything again instead of going on with an interrupted load")
	mediaType      := flag.String("media-type", "all", "media type: movie, tvshow, or all")
	country        := flag.String("country", "US", "ISO 3166-1 alpha-2 country code for streaming providers")
	minVotes       := flag.Int("min-votes", 100, "minimum vote_count to include (quality filter)")
	minPopularity  := flag.Float64("min-popularity", 5.0, "minimum TMDB popularity to include from bulk export (0=all)")
	batchSize      := flag.Int("batch-size", 50, "number of items to process per batch in vertical-trailers mode")
	flag.Parse()

	start, flush := time.Now(), telemetry.Start("cinova-ingestion")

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

	ctx := context.Background()

	pg, err := store.NewPostgresStore(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to connect to postgres")
	}
	defer pg.Close()

	tmdbClient := tmdb.NewClient(cfg.TMDBAPIKey)
	repo       := graph.NewRepository(pg.Pool())
	wikiClient := wikidata.NewClient()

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
			failed = append(failed, runFullIngestion(ctx, tmdbClient, repo, wikiClient, *country, *minVotes, *minPopularity, limiter, load("movie"), *restart))
		}
		if *mediaType == "tvshow" || *mediaType == "all" {
			failed = append(failed, runFullTVIngestion(ctx, tmdbClient, wikiClient, repo, *country, *minVotes, *minPopularity, limiter, load("tv"), *restart))
		}
		failed = append(failed, endLoad(ctx, repo, loads, errors.Join(failed...)))
	case "delta":
		if *mediaType == "movie" || *mediaType == "all" {
			failed = append(failed, runDeltaIngestion(ctx, tmdbClient, repo, wikiClient, *country, limiter))
		}
		if *mediaType == "tvshow" || *mediaType == "all" {
			failed = append(failed, runDeltaTVIngestion(ctx, tmdbClient, wikiClient, repo, *country, limiter))
		}
	case "enrich-only":
		enrichClient := enrichment.NewClient(cfg.AxonURL, cfg.AxonAPIKey, cfg.EnrichmentModel, telemetry.ModelCalls("enrichment", axon.NewTransport(1, enrichment.CallLimit, idleModel(ctx, cfg.RedisURL))))
		if *mediaType == "movie" || *mediaType == "all" {
			failed = append(failed, runEnrichOnly(ctx, enrichClient, repo))
		}
		if *mediaType == "tvshow" || *mediaType == "all" {
			failed = append(failed, runEnrichOnlyTV(ctx, enrichClient, repo))
		}
	case "plot-recovery":
		failed = append(failed, runPlotRecovery(ctx, repo, wikiClient.GetWikipediaPlot, time.Minute))
	case "assess":
		failed = append(failed, runAssessment(ctx, repo))
	case "vertical-trailers":
		failed = append(failed, runVerticalTrailerIngestion(ctx, repo, youtube.NewVerticalFinder(cfg.YouTubeAPIKey).FindVerticalTrailer, *batchSize))
	case "notify":
		failed = append(failed, runNotify(ctx, pg, cfg, tmdbClient, repo, limiter))
	default:
		log.Fatal().Str("mode", *mode).Msg("unknown mode; use full, delta, enrich-only, plot-recovery, assess, vertical-trailers, notify, or worker")
	}

	err = errors.Join(failed...)
	telemetry.JobEnded(*mode, start, err)
	flush() // here, because stopOn ends the process
	stopOn(err)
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

// runNotify sends push notifications.
func runNotify(ctx context.Context, pg *store.PostgresStore, cfg *config.Config, tmdbClient *tmdb.Client, repo *graph.Repository, limiter *rate.Limiter) error {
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

func runFullIngestion(ctx context.Context, tmdbClient *tmdb.Client, repo *graph.Repository, wikiClient *wikidata.Client, country string, minVotes int, minPopularity float64, limiter *rate.Limiter, load string, restart bool) error {
	log.Info().Float64("min_popularity", minPopularity).Msg("fetching bulk movie ID export from TMDB")

	ids, err := tmdbClient.GetBulkMovieIDs(ctx, minPopularity)
	if err != nil {
		return fmt.Errorf("fetch bulk movie IDs: %w", err)
	}

	log.Info().Int("total_ids", len(ids)).Int("min_votes", minVotes).Msg("bulk ID export fetched")

	var (
		processed = telemetry.Titles{Mode: "full", Done: true}
		skipped   atomic.Int64
		errors    = telemetry.Titles{Mode: "full"}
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
			ctx, end := telemetry.Title(ctx, movieID)
			defer end()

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
		Msg("phase 1 complete — all movies stored")

	// Wire Wikidata director influences
	return runWikidataInfluences(ctx, repo, wikiClient)
}

// ── Full TV Ingestion ──────────────────────────────────────────────────────────

func runFullTVIngestion(ctx context.Context, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, repo *graph.Repository, country string, minVotes int, minPopularity float64, limiter *rate.Limiter, load string, restart bool) error {
	log.Info().Float64("min_popularity", minPopularity).Msg("fetching bulk TV show ID export from TMDB")

	ids, err := tmdbClient.GetBulkTVShowIDs(ctx, minPopularity)
	if err != nil {
		return fmt.Errorf("fetch bulk TV IDs: %w", err)
	}

	log.Info().Int("total_ids", len(ids)).Int("min_votes", minVotes).Msg("TV bulk ID export fetched")

	var (
		processed = telemetry.Titles{Mode: "full", Done: true}
		skipped   atomic.Int64
		errors    = telemetry.Titles{Mode: "full"}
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
			ctx, end := telemetry.Title(ctx, showID)
			defer end()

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
		Msg("phase 1 complete — all TV shows stored")
	return nil
}

// ── Delta Movie Ingestion ──────────────────────────────────────────────────────

func runDeltaIngestion(ctx context.Context, tmdbClient *tmdb.Client, repo *graph.Repository, wikiClient *wikidata.Client, country string, limiter *rate.Limiter) error {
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
		processed = telemetry.Titles{Mode: "delta", Done: true}
		errors    = telemetry.Titles{Mode: "delta"}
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
			ctx, end := telemetry.Title(ctx, movieID)
			defer end()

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

func runDeltaTVIngestion(ctx context.Context, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, repo *graph.Repository, country string, limiter *rate.Limiter) error {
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
		processed = telemetry.Titles{Mode: "delta", Done: true}
		errors    = telemetry.Titles{Mode: "delta"}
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
			ctx, end := telemetry.Title(ctx, showID)
			defer end()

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

// filmStore is the part of the repository that stores what TMDB and Wikidata tell about films.
type filmStore interface {
	UpsertMovie(ctx context.Context, m *models.Movie) error
	UpsertMovieAward(ctx context.Context, tmdbID int64, award models.Award) error
	UpsertInfluenceRelationship(ctx context.Context, directorName, influencerName string) error
}

func storeMovie(ctx context.Context, repo filmStore, movie *models.Movie) error {
	if err := repo.UpsertMovie(ctx, movie); err != nil {
		return err
	}
	for _, award := range movie.Awards {
		if err := repo.UpsertMovieAward(ctx, movie.TMDBID, award); err != nil {
			return fmt.Errorf("award %s: %w", award.AwardName, err)
		}
	}
	return nil
}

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
		GraphPrestige: 0,   // added by AddDirectorInfluence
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

		movie.PlotSummary = plotForLoad(ctx, wikiClient.GetWikipediaPlot, movie.WikidataID)
	}

	movie.CinovaScore = scoring.ComputeFullScore(params, scoring.DefaultWeights())

	// Extract watch providers from already-fetched details — no extra API call needed.
	if offers, told := details.ProvidersForCountry(country); told {
		movie.Providers, movie.ProvidersCountry = offers, country
	}

	return movie, nil
}

// plotForLoad asks Wikipedia for a plot once, and does not wait when it is refused. A load goes on
// without an answer: the title keeps the plot that is stored, and the next load asks again.
func plotForLoad(ctx context.Context, find findPlot, wikidataID string) string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	plot, err := find(ctx, wikidataID)
	if err != nil {
		log.Warn().Err(err).Msg("no answer about the plot, the stored one stays")
	}
	return plot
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

		show.PlotSummary = plotForLoad(ctx, wikiClient.GetWikipediaPlot, show.WikidataID)
	}

	show.CinovaScore = scoring.ComputeFullScore(params, scoring.DefaultWeights())

	// Extract watch providers from already-fetched details — no extra API call.
	if offers, told := details.ProvidersForCountry(country); told {
		show.Providers, show.ProvidersCountry = offers, country
	}

	return show, nil
}

// runWikidataInfluences fetches from Wikidata which director influenced which, and stores it.
// Called once after full ingestion.
func runWikidataInfluences(ctx context.Context, repo *graph.Repository, wikiClient *wikidata.Client) error {
	log.Info().Msg("fetching director influence graph from Wikidata")

	influences, err := wikiClient.GetDirectorInfluencesWithLabels(ctx)
	if err != nil {
		return fmt.Errorf("influences between directors from Wikidata: %w", err)
	}

	if err := storeInfluences(ctx, repo, influences); err != nil {
		return err
	}
	log.Info().Int("pairs", len(influences)).Msg("influences between directors stored")
	return nil
}

// storeInfluences stops at the first failure. The write was repeated for half a minute then, so
// the database is away and the others would fail too, one after the other.
func storeInfluences(ctx context.Context, repo filmStore, influences []wikidata.InfluenceWithLabels) error {
	for _, inf := range influences {
		if err := repo.UpsertInfluenceRelationship(ctx, inf.DirectorName, inf.InfluencerName); err != nil {
			return fmt.Errorf("influence of %s on %s: %w", inf.InfluencerName, inf.DirectorName, err)
		}
	}
	return nil
}

// ── Enrich-Only Mode ───────────────────────────────────────────────────────────

// runEnrichOnly enriches the movies without cinova_synopsis.
func runEnrichOnly(ctx context.Context, enrichClient *enrichment.Client, repo *graph.Repository) error {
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
		return len(movies), stored, errors.Join(err, repo.MarkEnrichmentTried(ctx, "movie", ids, time.Now()))
	})
	runQualityCheck(ctx, repo, "phase2-final", 0)
	return forgetTries(ctx, repo, "movie", unanswered, err)
}

// runEnrichOnlyTV is the TV show counterpart of runEnrichOnly.
func runEnrichOnlyTV(ctx context.Context, enrichClient *enrichment.Client, repo *graph.Repository) error {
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
		return len(shows), stored, errors.Join(err, repo.MarkEnrichmentTried(ctx, "tv", ids, time.Now()))
	})
	return forgetTries(ctx, repo, "tv", unanswered, err)
}

type plotStore interface {
	GetMoviesWithoutPlot(ctx context.Context, except []int64, limit int) ([]models.Movie, error)
	UpdateMoviePlotSummary(ctx context.Context, tmdbID int64, plotSummary string) error
}

// findPlot returns the plot of a title by its Wikidata ID, or "" when Wikipedia has none.
type findPlot func(ctx context.Context, wikidataID string) (string, error)

// runPlotRecovery asks Wikipedia for the plots of the films that have none, the most popular first,
// until every film was looked for. The tenth failure one after another ends the run.
//
// A film for which nobody answered stays open for the next run. The run does not fail because of
// it: one film that never gets an answer would make every run fail, and nobody would look at them
// any more. It fails when no film got an answer, because that looks the same as an outage.
func runPlotRecovery(ctx context.Context, repo plotStore, find findPlot, longestWait time.Duration) error {
	const batchSize = 50
	var found, notFound, inARow int
	var open []int64
	var lastErr error
	for {
		movies, err := repo.GetMoviesWithoutPlot(ctx, open, batchSize)
		if err != nil {
			return err
		}
		if len(movies) == 0 {
			break
		}

		for _, m := range movies {
			plot, err := findPatiently(ctx, find, m.WikidataID, longestWait)
			if err != nil {
				if inARow++; inARow == 10 {
					return fmt.Errorf("plots: ten searches failed one after another, the last one with: %w", err)
				}
				log.Error().Err(err).Str("title", m.Title).Msg("search for a plot failed")
				open, lastErr = append(open, m.TMDBID), err
				continue
			}
			inARow = 0
			if plot == "" {
				notFound++
				plot = graph.NoPlot
			} else {
				found++
			}
			if err := repo.UpdateMoviePlotSummary(ctx, m.TMDBID, plot); err != nil {
				return fmt.Errorf("store the plot of %q: %w", m.Title, err)
			}
		}
		log.Info().Int("found", found).Int("not_found", notFound).Int("open", len(open)).Msg("plots: progress")
	}
	if found+notFound == 0 && lastErr != nil {
		return fmt.Errorf("plots: no film got an answer, the last search failed with: %w", lastErr)
	}
	log.Info().Int("found", found).Int("not_found", notFound).Int("open", len(open)).Msg("plots: every film was looked for")
	return nil
}

// findPatiently asks for a plot in a job that has time. When Wikidata or Wikipedia got too many
// questions, it waits as long as they say, but never longer than longestWait, and asks for the same
// film again. It gives up when they refuse five times.
func findPatiently(ctx context.Context, find findPlot, wikidataID string, longestWait time.Duration) (string, error) {
	for try := 1; ; try++ {
		askCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		plot, err := find(askCtx, wikidataID)
		cancel()
		var busy *wikidata.BusyError
		if try == 5 || !errors.As(err, &busy) {
			return plot, err
		}
		log.Info().Err(err).Msg("plots: waiting")
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(min(busy.After, longestWait)):
		}
	}
}

// runAssessment is an independent quality assessor for fully-enriched titles.
// It only evaluates titles where cinova_synopsis is populated (both phase 1 and
// phase 2 complete), giving a true picture of end-to-end data quality.
// Run with: --mode assess
func runAssessment(ctx context.Context, repo *graph.Repository) error {
	if !telemetry.TextLog() {
		return logAssessment(ctx, repo)
	}
	var failed []error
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
		failed = append(failed, err)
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
		fmt.Printf("║  MOVIE QUALITY ASSESSMENT  (enriched titles only)            ║\n")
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
		failed = append(failed, err)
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
		fmt.Printf("║  TV SHOW QUALITY ASSESSMENT  (enriched titles only)          ║\n")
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
	return errors.Join(failed...)
}

// runQualityCheck samples recently ingested films and logs a structured
// quality report. Called every qualityEvery items during ingest and enrich phases.
// Returns false if pass rate is below qualityMinPass (caller should log ERROR).
func runQualityCheck(ctx context.Context, repo *graph.Repository, phase string, n int64) bool {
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

// ── Vertical Trailer Ingestion ─────────────────────────────────────────────────

type trailerStore interface {
	GetMoviesWithoutVerticalTrailer(ctx context.Context, limit int) ([]models.Movie, error)
	SetVerticalTrailerKey(ctx context.Context, tmdbID int, verticalKey string) error
}

// runVerticalTrailerIngestion looks for portrait trailers until every film was looked for or the
// quota of the day is used up: YouTube allows 100 searches, and a film takes up to four.
// A film whose search failed stays open. The third failure ends the run.
func runVerticalTrailerIngestion(ctx context.Context, repo trailerStore, find func(title string, year int) (string, error), batchSize int) error {
	var found, notFound, failed int
	defer func() {
		telemetry.JobTitles("vertical-trailers", true, found+notFound)
		telemetry.JobTitles("vertical-trailers", false, failed)
	}()
	for {
		movies, err := repo.GetMoviesWithoutVerticalTrailer(ctx, batchSize)
		if err != nil {
			return err
		}
		if len(movies) == 0 {
			log.Info().Int("found", found).Int("not_found", notFound).Msg("vertical trailers: every film was looked for")
			return nil
		}

		for _, m := range movies {
			year := 0
			if len(m.ReleaseDate) >= 4 {
				year, _ = strconv.Atoi(m.ReleaseDate[:4])
			}
			key, err := find(m.Title, year)
			if errors.Is(err, youtube.ErrQuotaExceeded) {
				// Without any result the quota can also be zero
				level := zerolog.InfoLevel
				if found+notFound == 0 {
					level = zerolog.WarnLevel
				}
				log.WithLevel(level).Err(err).Int("found", found).Int("not_found", notFound).Msg("vertical trailers: the quota of the day is used up, the rest follows with the next run")
				return nil
			}
			if err != nil {
				if failed++; failed == 3 {
					return fmt.Errorf("vertical trailers: three searches failed, the last one with: %w", err)
				}
				log.Error().Err(err).Str("title", m.Title).Msg("vertical trailer search failed")
				continue
			}
			if key == "" {
				notFound++
				key = "NOT_FOUND"
			} else {
				found++
				log.Info().Str("title", m.Title).Int("year", year).Str("key", key).Msg("vertical trailer found")
			}
			if err := repo.SetVerticalTrailerKey(ctx, int(m.TMDBID), key); err != nil {
				return fmt.Errorf("store the vertical trailer of %q: %w", m.Title, err)
			}
		}
	}
}
