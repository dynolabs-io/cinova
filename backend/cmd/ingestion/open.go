package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/opendata"
	"github.com/dynolabs-io/cinova/backend/internal/scoring"
	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// runOpen loads the most popular titles of one type from the sources that need no key. A title that
// TMDB described stays as it is: TMDB knows more.
func runOpen[T any](ctx context.Context, tmdbClient *tmdb.Client, repo *graph.Repository, mediaType string, limit int, restart bool,
	read func(context.Context, []tmdb.Popular) ([]T, error), store func(context.Context, *graph.Repository, T) error) error {
	popular, err := tmdbClient.GetMostPopular(ctx, mediaType, limit)
	if err != nil {
		return err
	}
	titles, ids := map[int]tmdb.Popular{}, make([]int, 0, len(popular))
	for _, t := range popular {
		titles[t.ID] = t
		ids = append(ids, t.ID)
	}

	stored, failures := telemetry.Titles{Mode: "open", Done: true}, telemetry.Titles{Mode: "open"}
	start, unknown := time.Now(), 0
	err = loadAll(ctx, repo, "open "+mediaType, ids, restart, func(step []int) int {
		failedBefore := failures.Load()
		for some := range slices.Chunk(step, wikidata.MaxItems) {
			if ctx.Err() != nil {
				break
			}
			described, err := repo.FromTMDB(ctx, mediaType, some)
			var wanted []tmdb.Popular
			for _, id := range some {
				if !described[id] {
					wanted = append(wanted, titles[id])
				}
			}
			var found []T
			if err == nil {
				found, err = read(ctx, wanted)
			}
			if err != nil {
				log.Error().Err(err).Str("media_type", mediaType).Int("titles", len(wanted)).Msg("open sources gave no answer")
				failures.Add(int64(len(some)))
				continue
			}
			unknown += len(wanted) - len(found)
			for _, title := range found {
				if err := store(ctx, repo, title); err != nil {
					log.Error().Err(err).Str("media_type", mediaType).Msg("upsert failed")
					failures.Add(1)
					continue
				}
				stored.Add(1)
			}
		}
		log.Info().Str("media_type", mediaType).Int64("stored", stored.Load()).Int("unknown", unknown).Int64("errors", failures.Load()).
			Str("elapsed", time.Since(start).Round(time.Second).String()).Msg("open load progress")
		return int(failures.Load() - failedBefore)
	})
	if err != nil {
		return err
	}
	if n := failures.Load(); n > 0 {
		log.Warn().Str("media_type", mediaType).Int64("errors", n).Msg("some titles wait for the next open load")
	}
	return nil
}

func storeOpenMovie(ctx context.Context, repo *graph.Repository, m *opendata.Movie) error {
	params := scoring.ScoreParams{AwardScore: 0.5, Budget: m.Budget, Revenue: m.Revenue}
	setCritics(&m.Movie, &params, m.Critics)
	m.CinovaScore = scoring.ComputeFullScore(params, scoring.DefaultWeights())
	if err := storeMovie(ctx, repo, &m.Movie); err != nil {
		return err
	}
	// Nobody looks for an upright trailer without a key of YouTube: the reels show the ordinary one
	if err := repo.SetVerticalTrailerKey(ctx, int(m.TMDBID), m.TrailerYouTubeKey); err != nil {
		return err
	}
	for _, influence := range m.Influences {
		if err := repo.UpsertInfluenceRelationship(ctx, influence.DirectorName, influence.InfluencerName); err != nil {
			return err
		}
	}
	return storeThemes(ctx, repo, "movie", m.TMDBID, m.Themes)
}

func storeOpenShow(ctx context.Context, repo *graph.Repository, s *opendata.Show) error {
	params := scoring.ScoreParams{AwardScore: 0.5,
		CriticScore: scoring.Critics(s.Critics.RTScore, s.Critics.MetaScore, s.Critics.IMDbScore)}
	if s.VoteAverage > 0 {
		params.VoteAverage, params.VoteCount = s.VoteAverage, scoring.PriorVotes
	}
	s.CinovaScore = scoring.ComputeFullScore(params, scoring.DefaultWeights())
	if err := repo.UpsertTVShow(ctx, &s.TVShow); err != nil {
		return err
	}
	return storeThemes(ctx, repo, "tv", s.TMDBID, s.Themes)
}

func storeThemes(ctx context.Context, repo *graph.Repository, mediaType string, tmdbID int64, themes []models.Theme) error {
	for _, theme := range themes {
		if err := repo.UpsertTheme(ctx, int(tmdbID), theme.Name, theme.Score, mediaType); err != nil {
			return fmt.Errorf("theme %s: %w", theme.Name, err)
		}
	}
	return nil
}
