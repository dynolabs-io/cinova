package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rs/zerolog/log"
	"golang.org/x/time/rate"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

const (
	// userCopyDays is how long a copy is kept.
	userCopyDays = 14

	userCopyBatch = 1000
)

// runCopyUsers copies ratings, watchlists, dismissals and scoring profiles from the graph
// to Postgres.
func runCopyUsers(ctx context.Context, pg *store.PostgresStore, repo *graph.MovieRepository) error {
	copies, err := pg.ListUserCopies(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	n, err := pg.SaveUserCopy(ctx, now, repo.UserRecords(ctx))
	if err != nil {
		return err
	}
	log.Info().Int("records", n).Msg("user data copied")
	if err := checkShrunk(n, copies); err != nil {
		return err // no copy is deleted before somebody looked
	}
	return pg.DeleteUserCopies(ctx, now.AddDate(0, 0, -userCopyDays))
}

// checkShrunk makes the job fail when most user data is gone.
func checkShrunk(records int, copies []models.UserCopy) error {
	for _, c := range copies {
		if records < c.Records/2 {
			return fmt.Errorf("the graph has %d user records, the copy of %s has %d: if data was lost, run --mode=restore-users --copy=%[2]s",
				records, c.TakenAt.UTC().Format(time.RFC3339), c.Records)
		}
	}
	return nil
}

// runRestoreUsers brings a copy back. It works on an empty graph: titles that are not there
// are loaded from TMDB first. The copy must be named, because after a loss the newest one
// can be almost empty.
func runRestoreUsers(ctx context.Context, pg *store.PostgresStore, repo *graph.MovieRepository, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, country, takenAt string, limiter *rate.Limiter) error {
	copies, err := pg.ListUserCopies(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(copies, func(c models.UserCopy) bool { return c.TakenAt.UTC().Format(time.RFC3339) == takenAt })
	if i < 0 {
		for _, c := range copies {
			log.Info().Str("copy", c.TakenAt.UTC().Format(time.RFC3339)).Int("records", c.Records).Msg("available")
		}
		return errors.New("name one of the available copies with --copy=<time>")
	}
	at := copies[i].TakenAt

	titles, err := pg.UserCopyTitles(ctx, at)
	if err != nil {
		return err
	}
	missing, err := repo.MissingTitles(ctx, titles)
	if err != nil {
		return err
	}
	log.Info().Int("titles", len(missing)).Msg("loading titles that are not in the graph")
	failed := 0
	for _, t := range missing {
		if err := limiter.Wait(ctx); err != nil {
			return err
		}
		if err := loadTitle(ctx, repo, tmdbClient, wikiClient, t, country); err != nil {
			log.Error().Err(err).Str("media_type", t.MediaType).Int64("tmdb_id", t.TMDBID).Msg("title not loaded")
			if !errors.Is(err, tmdb.ErrNotFound) {
				failed++
			}
		}
	}

	// Only now, because loading titles can take hours and people sign in meanwhile
	records, written, batch := 0, 0, []models.UserRecord{}
	write := func() error {
		n, err := repo.RestoreUserRecords(ctx, batch)
		records, written, batch = records+len(batch), written+n, batch[:0]
		return err
	}
	for r, err := range pg.LoadUserCopy(ctx, at) {
		if err != nil {
			return err
		}
		if batch = append(batch, r); len(batch) == userCopyBatch {
			if err := write(); err != nil {
				return err
			}
		}
	}
	if err := write(); err != nil {
		return err
	}
	log.Info().Int("records", records).Int("restored", written).Msg("user data restored; the rest is of titles that are not in the graph")
	if failed > 0 {
		return fmt.Errorf("%d titles could not be loaded; run again to try them again", failed)
	}
	return nil
}

func loadTitle(ctx context.Context, repo *graph.MovieRepository, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, t models.TitleRef, country string) error {
	if t.MediaType == "tv" {
		show, err := fetchTVShow(ctx, tmdbClient, wikiClient, int(t.TMDBID), country)
		if err != nil {
			return err
		}
		return repo.UpsertTVShow(ctx, show)
	}
	movie, err := fetchMovie(ctx, tmdbClient, wikiClient, int(t.TMDBID), country)
	if err != nil {
		return err
	}
	return storeMovie(ctx, repo, movie)
}

func storeMovie(ctx context.Context, repo *graph.MovieRepository, movie *models.Movie) error {
	if err := repo.UpsertMovie(ctx, movie); err != nil {
		return err
	}
	for _, award := range movie.Awards {
		if err := repo.UpsertMovieAward(ctx, movie.TMDBID, award); err != nil {
			log.Debug().Err(err).Int64("tmdb_id", movie.TMDBID).Str("award", award.AwardName).Msg("award upsert failed")
		}
	}
	return nil
}
