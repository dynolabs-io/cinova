package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
	"github.com/dynolabs-io/cinova/backend/internal/axon"
	"github.com/dynolabs-io/cinova/backend/internal/chat"
	"github.com/dynolabs-io/cinova/backend/internal/config"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/handlers"
	"github.com/dynolabs-io/cinova/backend/internal/langflow"
	"github.com/dynolabs-io/cinova/backend/internal/search"
	"github.com/dynolabs-io/cinova/backend/internal/store"
	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
	"github.com/dynolabs-io/cinova/backend/internal/workflow"
)

// The size in bytes of what a caller may send.
const (
	maxJSON      = 64 << 10
	maxRecording = 26 << 20 // one of 25 MB in its form
)

func main() {
	defer telemetry.Start("cinova-api")()

	cfg, err := config.Load()
	if err != nil {
		log.Fatal().Err(err).Msg("failed to load config")
	}

	ctx := context.Background()

	// Connect to Postgres
	pg, err := store.NewPostgresStore(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to connect to postgres")
	}
	defer pg.Close()

	// Connect to Redis
	rdb, err := store.NewRedisStore(ctx, cfg.RedisURL)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to connect to redis")
	}
	defer rdb.Close()

	// Auth
	jwtSvc := auth.NewJWTService(cfg.JWTSecret, cfg.JWTAccessTTLSec, cfg.JWTRefreshTTLSec)
	authHandler := auth.NewHandler(pg, rdb, jwtSvc)

	// Handlers
	repo := graph.NewRepository(pg.Pool())
	movieHandler := handlers.NewMovieHandler(repo, rdb)
	interactionHandler := handlers.NewInteractionHandler(repo, pg, rdb)
	recommendHandler := handlers.NewRecommendHandler(repo, rdb)
	homeHandler := handlers.NewHomeHandler(repo, rdb)
	personHandler := handlers.NewPersonHandler(repo)
	pushTokenHandler := handlers.NewPushTokenHandler(pg)
	scoringHandler := handlers.NewScoringHandler(repo)
	sttHandler := handlers.NewSTTHandler(cfg)

	// Search
	modelCalls := axon.NewTransport(cfg.AxonMaxCalls, 5*time.Minute, func(ctx context.Context) {
		if err := rdb.MarkModelInUse(ctx); err != nil {
			log.Warn().Err(err).Msg("batch jobs cannot see that the model is in use")
		}
	})
	searchHandler := search.NewHandler(repo, rdb, cfg, telemetry.ModelCalls("search", modelCalls))

	// Chat service
	chatSvc := chat.New(repo, pg, cfg, telemetry.ModelCalls("chat", modelCalls))

	// Langflow client (optional — preferred runtime when LANGFLOW_URL + LANGFLOW_FLOW_ID are set)
	var langflowClient *langflow.Client
	if cfg.LangflowURL != "" && cfg.LangflowFlowID != "" {
		langflowClient = langflow.New(cfg.LangflowURL, cfg.LangflowFlowID, cfg.LangflowAPIKey)
		log.Info().Str("url", cfg.LangflowURL).Str("flow_id", cfg.LangflowFlowID).Msg("langflow: chat pipeline enabled")
	}

	// Temporal worker (optional — disabled when TEMPORAL_ADDRESS is unset or Langflow is active)
	temporalShutdown, temporalClient, err := workflow.Start(cfg.TemporalAddress, cfg.TemporalNamespace, chatSvc)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to start temporal worker")
	}
	defer temporalShutdown()

	candidatesHandler := handlers.NewCandidatesHandler(chatSvc)
	chatHandler := handlers.NewChatHandler(chatSvc, pg, langflowClient, temporalClient)

	// Router
	r := chi.NewRouter()

	// CORS — allow any origin for mobile clients
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-Device-ID", "X-Session-ID"},
		ExposedHeaders:   []string{"Link"},
		AllowCredentials: false,
		MaxAge:           300,
	}))

	// Standard middleware
	r.Use(middleware.RequestID)
	r.Use(telemetry.Requests)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(90 * time.Second))

	// Internal routes (cluster-only — not exposed via ingress)
	r.Route("/internal/v1", func(r chi.Router) {
		r.Use(middleware.RequestSize(maxJSON))
		r.Post("/candidates", candidatesHandler.GetCandidates)
	})

	// Health endpoints (no auth)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	})

	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		rCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		if err := pg.Ping(rCtx); err != nil {
			log.Error().Err(err).Msg("readyz: postgres not ready")
			http.Error(w, `{"status":"not ready","reason":"postgres"}`, http.StatusServiceUnavailable)
			return
		}
		if err := rdb.Ping(rCtx); err != nil {
			log.Error().Err(err).Msg("readyz: redis not ready")
			http.Error(w, `{"status":"not ready","reason":"redis"}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ready"}`))
	})

	// API v1
	r.Route("/api/v1", func(r chi.Router) {
		// Auth routes (no session required)
		r.Route("/auth", func(r chi.Router) {
			r.Use(middleware.RequestSize(maxJSON))
			r.Post("/anonymous", authHandler.AnonymousHandler)
			r.Post("/signup", authHandler.SignupHandler)
			r.Post("/login", authHandler.LoginHandler)
			r.Post("/refresh", authHandler.RefreshHandler)
			r.Post("/logout", authHandler.LogoutHandler)
		})

		// Public content routes (no auth required)
		r.Get("/trending", movieHandler.GetTrending)
		r.Get("/popular", movieHandler.GetPopular)
		r.Get("/discover/reels", movieHandler.GetReels)
		r.Get("/discover/mosaic", movieHandler.GetDiscoverMosaic)
		r.Get("/movie/{id}", movieHandler.GetMovie)
		r.Get("/movie/{id}/providers", movieHandler.GetMovieProviders)
		r.Get("/tv/{id}", movieHandler.GetTV)
		r.Get("/person/{id}", personHandler.GetPerson)
		r.Get("/award/{wikidata_id}/winners", movieHandler.GetAwardWinners)
		r.Get("/embed/{key}", handlers.ServeEmbed)

		// Protected routes (require valid JWT)
		r.Group(func(r chi.Router) {
			r.Use(authHandler.ExtractSession)
			r.Get("/search", searchHandler.SearchHandler)
			r.Get("/recommend", recommendHandler.GetRecommendations)
			r.Get("/movie/{id}/similar", recommendHandler.GetSimilar("movie"))
			r.Get("/tv/{id}/similar", recommendHandler.GetSimilar("tv"))
			r.Get("/home", homeHandler.GetHome)

			// Not in the route below: a recording is larger than its other requests
			r.With(middleware.RequestSize(maxRecording), handlers.Costly(rdb, "stt")).Post("/me/stt", sttHandler.Transcribe)

			// User interaction routes
			r.Route("/me", func(r chi.Router) {
				r.Use(middleware.RequestSize(maxJSON))
				r.Delete("/", authHandler.DeleteAccountHandler)
				r.Post("/rate", interactionHandler.Rate)
				r.Post("/save", interactionHandler.Save)
				r.Delete("/save", interactionHandler.Unsave)
				r.Post("/dismiss", interactionHandler.Dismiss)
				r.Get("/watchlist", interactionHandler.GetWatchlist)
				r.Post("/push-token", pushTokenHandler.RegisterPushToken)
				r.Delete("/push-token", pushTokenHandler.DeletePushToken)
				r.Get("/scoring-profile", scoringHandler.GetScoringProfile)
				r.Put("/scoring-profile", scoringHandler.SetScoringProfile)
				r.With(handlers.Costly(rdb, "chat")).Post("/chat", chatHandler.Chat)
				r.With(handlers.Costly(rdb, "chat")).Post("/chat/stream", chatHandler.ChatStream)
				r.Get("/chat/sessions", chatHandler.ListSessions)
				r.Get("/chat/sessions/{conv_id}/messages", chatHandler.GetSessionMessages)
			})
		})
	})

	srv := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 120 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Start server in background
	serverErr := make(chan error, 1)
	go func() {
		log.Info().Str("addr", srv.Addr).Msg("cinova api listening")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	// Wait for shutdown signal
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)

	select {
	case sig := <-quit:
		log.Info().Str("signal", sig.String()).Msg("shutdown signal received")
	case err := <-serverErr:
		log.Fatal().Err(err).Msg("server error")
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error().Err(err).Msg("graceful shutdown failed")
	}
	log.Info().Msg("server stopped")
}
