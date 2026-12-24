package main

import (
	"context"
	"errors"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
)

// logAssessment is runAssessment for a log that no person reads: one line for the films and one for
// the shows, in place of the tables.
func logAssessment(ctx context.Context, repo *graph.Repository) error {
	var failed []error
	for _, titles := range []struct {
		name   string
		assess func(context.Context, int) (*graph.AssessmentReport, error)
	}{{"movies", repo.AssessEnrichedMovies}, {"tv shows", repo.AssessEnrichedTVShows}} {
		report, err := titles.assess(ctx, 100)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		log.Info().Interface("report", report).Msg("ASSESSMENT: " + titles.name)
	}
	return errors.Join(failed...)
}
