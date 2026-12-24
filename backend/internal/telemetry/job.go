package telemetry

import (
	"context"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var (
	jobTitles, _  = meter.Int64Counter("cinova.job.titles", metric.WithDescription("Titles that a job has done, or failed to do"))
	jobSeconds, _ = meter.Float64Gauge("cinova.job.duration", metric.WithUnit("s"), metric.WithDescription("How long the last run took"))
	jobSuccess, _ = meter.Float64Gauge("cinova.job.last_success.timestamp", metric.WithUnit("s"), metric.WithDescription("When the last run without a failure ended"))
)

// JobTitles counts titles of a job that are done or that failed.
func JobTitles(mode string, done bool, n int) {
	jobTitles.Add(context.Background(), int64(n), metric.WithAttributes(attribute.String("mode", mode), outcome(done)))
}

// Titles is a counter for the log of a job that also counts for JobTitles.
type Titles struct {
	atomic.Int64
	Mode string
	Done bool
}

func (t *Titles) Add(n int64) int64 {
	JobTitles(t.Mode, t.Done, int(n))
	return t.Int64.Add(n)
}

// Title traces the work of a job on one title.
func Title(ctx context.Context, tmdbID int) (_ context.Context, end func()) {
	ctx, span := tracer.Start(ctx, "title")
	span.SetAttributes(attribute.Int("tmdb_id", tmdbID))
	return ctx, func() { span.End() }
}

// JobEnded reports how a run ended.
func JobEnded(mode string, start time.Time, err error) {
	ctx, of := context.Background(), attribute.String("mode", mode)
	jobSeconds.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(of, outcome(err == nil)))
	if err == nil {
		jobSuccess.Record(ctx, float64(time.Now().Unix()), metric.WithAttributes(of))
	}
}

func outcome(done bool) attribute.KeyValue {
	if done {
		return attribute.String("outcome", "done")
	}
	return attribute.String("outcome", "failed")
}
