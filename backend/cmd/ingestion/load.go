package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/enrichment"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/scoring"
	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
)

const (
	// loadStep is how many titles a full load does before it saves its position: about two
	// minutes of work that a restart repeats.
	loadStep = 500

	// loadResumeWithin is how old an earlier load can be to go on with it. It is less than
	// the week between two loads.
	loadResumeWithin = 6 * 24 * time.Hour

	// maxFailedCalls is after how many failed calls in a row an enrichment stops.
	maxFailedCalls = 5

	// enrichRetryAfter is when a title without a synopsis is tried again.
	enrichRetryAfter = 3 * 24 * time.Hour
)

type loadPositions interface {
	LoadPosition(ctx context.Context, load string, since time.Time) (int, time.Time, error)
	SaveLoadPosition(ctx context.Context, load string, startedAt time.Time, lastID int) error
}

// loadAll runs do for all IDs, in steps, and goes on where an interrupted load with the same
// name stopped. do returns how many of its IDs failed. When the source is down the load stops,
// so that the next run tries the step again. IDs that are new in the list since the interrupted
// load began can be left out until the next one.
func loadAll(ctx context.Context, pos loadPositions, load string, ids []int, restart bool, do func(ids []int) (failed int)) error {
	slices.Sort(ids)
	startedAt := time.Now()
	if !restart {
		last, began, err := pos.LoadPosition(ctx, load, startedAt.Add(-loadResumeWithin))
		if err != nil {
			return err
		}
		if last > 0 {
			startedAt = began
			i, _ := slices.BinarySearch(ids, last+1)
			ids = ids[i:]
			log.Info().Str("load", load).Time("began", began).Int("after_id", last).Int("left", len(ids)).
				Msg("going on with an earlier full load, --restart loads everything again")
		}
	}
	for step := range slices.Chunk(ids, loadStep) {
		failed := do(step)
		if err := ctx.Err(); err != nil {
			return err
		}
		if sourceDown(failed, len(step)) {
			return fmt.Errorf("full load (%s) stopped: %d of %d titles failed after ID %d", load, failed, len(step), step[0]-1)
		}
		if err := pos.SaveLoadPosition(ctx, load, startedAt, step[len(step)-1]); err != nil {
			return err
		}
	}
	return nil
}

type loadEnd interface {
	AddDirectorInfluence(ctx context.Context, weight float64) error
	ForgetLoads(ctx context.Context, loads []string) error
	Vacuum(ctx context.Context) error
}

// endLoad does what a full load needs once at its end. The loads keep their positions when they
// failed, or when a step here fails: a run that repeats it does not load everything again.
func endLoad(ctx context.Context, repo loadEnd, loads []string, failed error) error {
	err := repo.AddDirectorInfluence(ctx, scoring.DefaultWeights().Prestige)
	if failed == nil && err == nil {
		err = repo.ForgetLoads(ctx, loads)
	}
	if err := repo.Vacuum(ctx); err != nil {
		log.Warn().Err(err).Msg("no new statistics of the titles: searches can be slow until PostgreSQL makes them itself")
	}
	return err
}

// enrichAll gives every title without a synopsis one try, most popular first. Titles that got
// none in an earlier run follow after enrichRetryAfter, one by one, because one title can spoil
// the answer for all others in its call. batch takes up to size titles that were never tried,
// or were last tried before triedBefore, and remembers the try. With a limit the run ends after that
// many titles, and the next one goes on.
func enrichAll(ctx context.Context, mediaType string, limit int, batch func(triedBefore time.Time, size int) (taken, stored int, err error)) error {
	total, tried, start := 0, 0, time.Now()
	var noAnswer error
	for _, again := range []bool{false, true} {
		triedBefore, size := time.Time{}, enrichment.BatchSize
		if again {
			triedBefore, size = start.Add(-enrichRetryAfter), 1
		}
		for failures := 0; failures < maxFailedCalls && (limit <= 0 || tried < limit); {
			taken, stored, err := batch(triedBefore, size)
			tried += taken
			if err := ctx.Err(); err != nil {
				return err
			}
			if taken == 0 {
				if err != nil {
					return err
				}
				break
			}
			total += stored
			telemetry.JobTitles("enrich-only", true, stored)
			telemetry.JobTitles("enrich-only", false, taken-stored)
			if stored > 0 {
				failures = 0
				log.Info().Str("media_type", mediaType).Int("enriched", total).
					Str("elapsed", time.Since(start).Round(time.Second).String()).Msg("enrichment progress")
				continue
			}
			failures++
			if !again && errors.Is(err, enrichment.ErrNoAnswer) {
				noAnswer = err
			}
			if err == nil {
				err = errors.New("the answer has no text for any title")
			}
			log.Warn().Err(err).Str("media_type", mediaType).Bool("again", again).Int("failures", failures).Msg("enrichment call failed")
			// Titles that failed before say little about the model: the others of them follow tomorrow
			if failures == maxFailedCalls && !again {
				return finalError{fmt.Errorf("enrichment of %s stopped after %d failed calls in a row: %w", mediaType, failures, err)}
			}
		}
	}
	if total == 0 && noAnswer != nil { // too few new titles for maxFailedCalls
		return finalError{fmt.Errorf("enrichment of %s: %w", mediaType, noAnswer)}
	}
	log.Info().Str("media_type", mediaType).Int("enriched", total).Msg("enrichment complete")
	return nil
}

// forgetTries makes titles new again when the run failed and the model gave no answer for them.
// The tries go from the most popular title down, so those would otherwise wait the longest.
func forgetTries(ctx context.Context, repo *graph.Repository, mediaType string, ids []int64, runErr error) error {
	if len(ids) == 0 || !errors.As(runErr, &finalError{}) {
		return runErr
	}
	return errors.Join(runErr, repo.MarkEnrichmentTried(ctx, mediaType, ids, time.Time{}))
}

// sourceDown tells whether so many titles failed that the source is probably down.
func sourceDown(failed, total int) bool {
	return failed > max(total/2, 10)
}

// isGone tells whether TMDB no longer has the title. Its lists can name titles that are deleted.
func isGone(err error) bool {
	return errors.Is(err, tmdb.ErrNotFound)
}

// finalError is a failure that stays when the run is repeated at once.
type finalError struct{ error }

func (e finalError) Unwrap() error { return e.error }
