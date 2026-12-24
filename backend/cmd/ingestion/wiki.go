package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

const (
	// patience is how much time the workers together may lose without one answer in between. Then
	// nobody asks for the time of a breather. Two plots that hang (30 seconds each) are not enough.
	patience = 65 * time.Second
	breather = 5 * time.Minute

	// longestWait is how long a load waits at once when Wikidata got too many questions.
	longestWait = 2 * time.Minute
)

// wikiLoad is Wikidata and Wikipedia for the titles of one load.
type wikiLoad struct {
	client               *wikidata.Client
	forCritics, forPlots source
	unanswered           atomic.Int64 // titles for which critics or awards are missing
	minVotes             int          // nobody is asked about a title with fewer: the load does not store it
}

func newWikiLoad(client *wikidata.Client) *wikiLoad {
	now := time.Now()
	return &wikiLoad{client: client, forCritics: source{began: now}, forPlots: source{began: now}}
}

// about returns the critics and awards of a title, and its plot. Without an answer they are nil and
// "", and complete is false when a part of the critics and awards is missing. The title then keeps
// what is stored, and the next load asks again.
func (w *wikiLoad) about(ctx context.Context, tmdbID int, wikidataID string) (critics *wikidata.MovieEnrichment, complete bool, plot string) {
	critics, criticsErr := w.critics(ctx, wikidataID)
	if criticsErr != nil {
		w.unanswered.Add(1)
	}
	plot, plotErr := w.plot(ctx, wikidataID)
	if criticsErr != nil || plotErr != nil {
		log.Warn().AnErr("critics", criticsErr).AnErr("plot", plotErr).Int("tmdb_id", tmdbID).
			Msg("no answer from Wikidata or Wikipedia, what is stored stays")
	}
	return critics, criticsErr == nil, plot
}

// critics asks a second time when Wikidata got too many questions.
func (w *wikiLoad) critics(ctx context.Context, wikidataID string) (found *wikidata.MovieEnrichment, err error) {
	question := func(ctx context.Context) (err error) {
		found, err = w.client.GetMovieEnrichment(ctx, wikidataID)
		return err
	}
	err = w.forCritics.ask(ctx, longestWait, 15*time.Second, question)
	if errors.As(err, new(*wikidata.BusyError)) {
		err = w.forCritics.ask(ctx, longestWait, 15*time.Second, question)
	}
	return found, err
}

// plot never waits: plot-recovery has time for that.
func (w *wikiLoad) plot(ctx context.Context, wikidataID string) (plot string, err error) {
	err = w.forPlots.ask(ctx, 0, 30*time.Second, func(ctx context.Context) (err error) {
		plot, err = w.client.GetWikipediaPlot(ctx, wikidataID)
		return err
	})
	return plot, err
}

// source is who answers one kind of question, for all workers of a load. When it got too many
// questions, no title begins to ask before the time that it names. When it hangs, it would take up
// to half a minute from each title, and days from a load: the load goes on without it for a while.
type source struct {
	began time.Time

	mu     sync.Mutex
	quiet  time.Time     // nobody asks before
	why    error         // what the last question got in place of an answer
	lost   time.Duration // since the last answer, the sum of all workers
	waited time.Duration // until quiet, in the whole load, for each worker
}

// ask puts a question when the source may be asked, and lets all workers know how that went.
func (s *source) ask(ctx context.Context, longestWait, limit time.Duration, question func(context.Context) error) error {
	for {
		pause, err := s.pause(longestWait)
		if err != nil {
			return err
		}
		if pause == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}

	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	err := question(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.lost = 0
		return nil
	}
	s.why = err
	var pause time.Duration
	if s.lost += time.Since(start); s.lost > patience {
		pause = breather
	}
	var busy *wikidata.BusyError
	if errors.As(err, &busy) {
		pause = max(pause, busy.After)
	}
	if quiet := time.Now().Add(pause); quiet.After(s.quiet) {
		s.quiet = quiet
	}
	return err
}

// pause returns how long a title has to wait before it asks. It returns an error when the title
// shall go without an answer: when the wait is too long, when the source hangs, or when the load
// already waited for half of its time and once more.
func (s *source) pause(longestWait time.Duration) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pause := max(time.Until(s.quiet), 0)
	if pause == 0 {
		return 0, nil
	}
	if pause > longestWait || s.lost > patience || s.waited > longestWait+time.Since(s.began)/2 {
		return 0, fmt.Errorf("not asked, because an earlier question got no answer: %v", s.why)
	}
	s.waited += pause / workers
	return pause, nil
}
