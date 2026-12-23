package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"
	"golang.org/x/time/rate"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// runCopyUsers copies ratings, watchlists, dismissals and scoring profiles from the graph
// to Postgres.
func runCopyUsers(ctx context.Context, pg *store.PostgresStore, repo *graph.MovieRepository) error {
	records, err := repo.UserRecords(ctx)
	if err != nil {
		return err
	}
	copies, err := pg.ListUserCopies(ctx)
	if err != nil {
		return err
	}
	if err := pg.SaveUserCopy(ctx, time.Now().UTC().Truncate(time.Second), records); err != nil {
		return err
	}
	log.Info().Int("records", len(records)).Msg("user data copied")
	return checkShrunk(len(records), copies)
}

// checkShrunk makes the job fail when most user data is gone, so that somebody looks before
// the last good copy is deleted.
func checkShrunk(records int, copies []models.UserCopy) error {
	for _, c := range copies {
		if records < c.Records/2 {
			return fmt.Errorf("the graph has %d user records, the copy of %s has %d: if data was lost, run --mode=restore-users --copy=%[2]s",
				records, c.TakenAt.UTC().Format(time.RFC3339), c.Records)
		}
	}
	return nil
}

// runRestoreUsers brings a copy back, the newest one if takenAt is empty. It works on an
// empty graph: titles that are not there are loaded from TMDB first.
func runRestoreUsers(ctx context.Context, pg *store.PostgresStore, repo *graph.MovieRepository, tmdbClient *tmdb.Client, wikiClient *wikidata.Client, country, takenAt string, limiter *rate.Limiter) error {
	copies, err := pg.ListUserCopies(ctx)
	if err != nil {
		return err
	}
	var chosen *models.UserCopy
	for i, c := range copies {
		at := c.TakenAt.UTC().Format(time.RFC3339)
		log.Info().Str("copy", at).Int("records", c.Records).Msg("available")
		if chosen == nil && (takenAt == "" || takenAt == at) {
			chosen = &copies[i]
		}
	}
	if chosen == nil {
		return errors.New("there is no such copy")
	}
	records, err := pg.LoadUserCopy(ctx, chosen.TakenAt)
	if err != nil {
		return err
	}

	var titles []models.TitleRef
	for _, r := range records {
		if r.Kind != "PROFILE" {
			titles = append(titles, models.TitleRef{MediaType: r.MediaType, TMDBID: r.TMDBID})
		}
	}
	missing, err := repo.MissingTitles(ctx, titles)
	if err != nil {
		return err
	}
	log.Info().Int("titles", len(missing)).Msg("loading titles that are not in the graph")
	for _, t := range missing {
		if err := limiter.Wait(ctx); err != nil {
			return err
		}
		if err := loadTitle(ctx, repo, tmdbClient, wikiClient, t, country); err != nil {
			log.Error().Err(err).Str("media_type", t.MediaType).Int64("tmdb_id", t.TMDBID).Msg("title not loaded")
		}
	}

	written, err := repo.RestoreUserRecords(ctx, records)
	if err != nil {
		return err
	}
	log.Info().Time("copy", chosen.TakenAt).Int("restored", written).Int("records", len(records)).Msg("user data restored")
	if written < len(records) {
		return fmt.Errorf("%d records are of titles that could not be loaded; running again tries them again", len(records)-written)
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
	return repo.UpsertMovie(ctx, movie)
}
