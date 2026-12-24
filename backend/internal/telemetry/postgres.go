package telemetry

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

// Queries traces the SQL statements inside a request or a title that is traced. A statement is
// shown as it is in the code, with $1 where a value goes. The values are left out.
type Queries struct{}

func (Queries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	return startQuery(ctx, semconv.DBQueryText(q.SQL))
}

func (Queries) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	endQuery(ctx, q.Err)
}

func (Queries) TraceBatchStart(ctx context.Context, _ *pgx.Conn, b pgx.TraceBatchStartData) context.Context {
	return startQuery(ctx, semconv.DBOperationBatchSize(b.Batch.Len()))
}

func (Queries) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, q pgx.TraceBatchQueryData) {
	if q.Err != nil {
		fail(trace.SpanFromContext(ctx), q.Err)
	}
}

func (Queries) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, b pgx.TraceBatchEndData) {
	endQuery(ctx, b.Err)
}

func startQuery(ctx context.Context, what attribute.KeyValue) context.Context {
	if !trace.SpanFromContext(ctx).IsRecording() {
		return ctx
	}
	ctx, _ = tracer.Start(ctx, "postgresql", trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(semconv.DBSystemNamePostgreSQL, what))
	return ctx
}

func endQuery(ctx context.Context, err error) {
	span := trace.SpanFromContext(ctx)
	if err != nil {
		fail(span, err)
	}
	span.End()
}

// Pool measures the connections of the pool of this process.
func Pool(pool *pgxpool.Pool) {
	open, _ := meter.Int64ObservableUpDownCounter("db.client.connection.count", metric.WithDescription("Connections to PostgreSQL, by state"))
	most, _ := meter.Int64ObservableUpDownCounter("db.client.connection.max", metric.WithDescription("How many connections the pool can open"))
	waits, _ := meter.Int64ObservableCounter("cinova.db.pool.waits", metric.WithDescription("How often a query waited until a connection was free or a new one was open. Those that gave up are not in it"))
	state := func(s string) metric.MeasurementOption {
		return metric.WithAttributes(attribute.String("db.client.connection.state", s))
	}
	idle, used := state("idle"), state("used")
	_, _ = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		now := pool.Stat()
		o.ObserveInt64(open, int64(now.IdleConns()), idle)
		o.ObserveInt64(open, int64(now.AcquiredConns()), used)
		o.ObserveInt64(most, int64(now.MaxConns()))
		o.ObserveInt64(waits, now.EmptyAcquireCount())
		return nil
	}, open, most, waits)
}
