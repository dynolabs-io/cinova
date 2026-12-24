package main

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

const (
	// patience is how long a load waits in vain for critics and awards, besides a tenth of its own
	// time, and as long again for plots.
	patience = 5 * time.Minute

	// longestWait is how long a load waits at once when Wikidata got too many questions.
	longestWait = 30 * time.Second
)

var errNotAsked = errors.New("not asked, because this load already waited too long in vain")

// wikiLoad is Wikidata and Wikipedia for the titles of one load. A source that hangs would take
// most of a minute from each title, and days from a load. So the titles share one patience: when
// it is used up, they are loaded without asking, until the load has run long enough to try again.
type wikiLoad struct {
	client                     *wikidata.Client
	began                      time.Time
	lostOnCritics, lostOnPlots atomic.Int64 // nanoseconds, the sum of all workers
	unanswered                 atomic.Int64 // titles without an answer about critics and awards
}

func newWikiLoad(client *wikidata.Client) *wikiLoad {
	return &wikiLoad{client: client, began: time.Now()}
}

// about returns the critics and awards of a title, and its plot. They are nil and "" when nobody
// answered. The title then keeps what is stored, and the next load asks again.
func (w *wikiLoad) about(ctx context.Context, tmdbID int, wikidataID string) (*wikidata.MovieEnrichment, string) {
	critics, criticsErr := w.critics(ctx, wikidataID)
	if criticsErr != nil {
		w.unanswered.Add(1)
	}
	plot, plotErr := w.plot(ctx, wikidataID)
	if criticsErr != nil || plotErr != nil {
		log.Warn().AnErr("critics", criticsErr).AnErr("plot", plotErr).Int("tmdb_id", tmdbID).
			Msg("no answer from Wikidata or Wikipedia, what is stored stays")
	}
	return critics, plot
}

func (w *wikiLoad) critics(ctx context.Context, wikidataID string) (*wikidata.MovieEnrichment, error) {
	if w.gaveUp(&w.lostOnCritics) {
		return nil, errNotAsked
	}
	critics, lost, err := askPatiently(ctx, w.client.GetMovieEnrichment, wikidataID, longestWait)
	w.lostOnCritics.Add(int64(lost))
	return critics, err
}

// plot asks once, and does not wait when it is refused: plot-recovery has time for that.
func (w *wikiLoad) plot(ctx context.Context, wikidataID string) (string, error) {
	if w.gaveUp(&w.lostOnPlots) {
		return "", errNotAsked
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := time.Now()
	plot, err := w.client.GetWikipediaPlot(ctx, wikidataID)
	if err != nil {
		w.lostOnPlots.Add(int64(time.Since(start)))
	}
	return plot, err
}

func (w *wikiLoad) gaveUp(lost *atomic.Int64) bool {
	return time.Duration(lost.Load())/workers > patience+time.Since(w.began)/10
}
