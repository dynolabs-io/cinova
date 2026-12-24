package main

import (
	"context"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
)

// logAssessment is runAssessment for a log that no person reads: one line for the films and one for
// the shows, in place of the tables.
func logAssessment(ctx context.Context, repo *graph.Repository) {
	for _, titles := range []struct {
		name   string
		assess func(context.Context, int) (*graph.AssessmentReport, error)
	}{{"movies", repo.AssessEnrichedMovies}, {"tv shows", repo.AssessEnrichedTVShows}} {
		report, err := titles.assess(ctx, 100)
		if err != nil {
			log.Error().Err(err).Msg("assessment: " + titles.name + " failed")
			continue
		}
		log.Info().Interface("report", report).Msg("ASSESSMENT: " + titles.name)
	}
}
