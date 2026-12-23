package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	// loadStep is how many titles a full load does before it saves its position: about two
	// minutes of work that a restart repeats.
	loadStep = 500

	// loadResumeWithin is how old an earlier load can be to go on with it. It is less than
	// the week between two loads.
	loadResumeWithin = 6 * 24 * time.Hour

	// maxFailedBatches is after how many failed batches in a row an enrichment stops.
	maxFailedBatches = 3
)

type loadPositions interface {
	LoadPosition(ctx context.Context, mediaType string, since time.Time) (int, time.Time, error)
	SaveLoadPosition(ctx context.Context, mediaType string, startedAt time.Time, lastID int) error
}

// loadAll runs load for all IDs, in steps, and goes on where an interrupted load stopped.
// load returns how many of its IDs failed. When more than half of a step fails the source
// is probably down: the load stops there, so that the next run tries the step again.
func loadAll(ctx context.Context, pos loadPositions, mediaType string, ids []int, restart bool, load func(ids []int) (failed int)) error {
	slices.Sort(ids)
	startedAt := time.Now()
	if !restart {
		last, began, err := pos.LoadPosition(ctx, mediaType, startedAt.Add(-loadResumeWithin))
		if err != nil {
			return err
		}
		if last > 0 {
			startedAt = began
			i, _ := slices.BinarySearch(ids, last+1)
			ids = ids[i:]
			log.Info().Str("media_type", mediaType).Time("began", began).Int("after_id", last).Int("left", len(ids)).
				Msg("going on with an earlier full load, --restart loads everything again")
		}
	}
	for step := range slices.Chunk(ids, loadStep) {
		failed := load(step)
		if err := ctx.Err(); err != nil {
			return err
		}
		if failed > len(step)/2 {
			return fmt.Errorf("full load of %s stopped: %d of %d titles failed after ID %d", mediaType, failed, len(step), step[0]-1)
		}
		if err := pos.SaveLoadPosition(ctx, mediaType, startedAt, step[len(step)-1]); err != nil {
			return err
		}
	}
	return nil
}

// enrichAll tries every title without a synopsis once, most popular first. batch takes the
// next titles after leaving out skip of them, and returns how many it took and how many of
// those have a synopsis now.
func enrichAll(ctx context.Context, mediaType string, batch func(skip int) (taken, stored int, err error)) error {
	skip, total, failures, start := 0, 0, 0, time.Now()
	for {
		taken, stored, err := batch(skip)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		skip += taken - stored // they are still first in line
		total += stored
		if err != nil {
			failures++
			log.Warn().Err(err).Str("media_type", mediaType).Int("failures", failures).Msg("enrichment batch failed")
			if failures == maxFailedBatches {
				return fmt.Errorf("enrichment of %s stopped after %d failed batches in a row: %w", mediaType, failures, err)
			}
			continue
		}
		failures = 0
		if taken == 0 {
			break
		}
		log.Info().Str("media_type", mediaType).Int("enriched", total).Int("left_out", skip).
			Str("elapsed", time.Since(start).Round(time.Second).String()).Msg("enrichment progress")
	}
	log.Info().Str("media_type", mediaType).Int("enriched", total).Int("left_out", skip).Msg("enrichment complete")
	return nil
}
