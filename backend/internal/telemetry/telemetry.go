// Package telemetry is how the programs tell what they do: JSON lines on standard output, and
// traces and metrics over OTLP when OTEL_EXPORTER_OTLP_ENDPOINT is set.
//
// Nothing of it may hold what a person typed, who the person is, or a value of a SQL statement.
// So all spans and metrics are made here, with attributes that are named one by one, and the
// text of an error goes through Safe.
package telemetry

import (
	"cmp"
	"context"
	stdlog "log"
	"os"
	"time"

	"github.com/go-logr/stdr"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/time/rate"
)

const (
	scope = "github.com/dynolabs-io/cinova/backend"

	// tracedShare is how many of the traces are kept, unless OTEL_TRACES_SAMPLER says otherwise.
	tracedShare = 0.25

	// flushLimit is how long the end of a program waits for the collector.
	flushLimit = 5 * time.Second
)

// version is set by the build of the image.
var version string

// Without a provider these do nothing.
var (
	tracer = otel.Tracer(scope)
	meter  = otel.Meter(scope)
)

// Start sets up the log, and the export of traces and metrics if an address for it is set. The
// export works in the background with a bounded queue: without the collector the program goes on
// and loses the traces. stop sends what is left, call it before the program ends.
func Start(service string) (stop func()) {
	setUpLog()
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func() {}
	}

	otel.SetLogger(stdr.New(stdlog.Default())) // it tells which variable is wrong
	seldom := rate.Sometimes{Interval: 10 * time.Minute}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		seldom.Do(func() { log.Warn().Err(err).Msg("traces or metrics are lost, the program goes on") })
	}))

	ctx := context.Background()
	spans, err := otlptracegrpc.New(ctx)
	if err != nil {
		otel.Handle(err)
		return func() {}
	}
	metrics, err := otlpmetricgrpc.New(ctx)
	if err != nil {
		otel.Handle(err)
		return func() {}
	}

	// The instance keeps the numbers of two pods apart. The variables come last, so they win.
	instance, _ := os.Hostname()
	res, err := resource.New(ctx,
		resource.WithAttributes(semconv.ServiceName(service), semconv.ServiceVersion(cmp.Or(version, "unknown")), semconv.ServiceInstanceID(instance)),
		resource.WithTelemetrySDK(),
		resource.WithFromEnv())
	if err != nil {
		otel.Handle(err) // res has the parts that are right
	}

	options := []sdktrace.TracerProviderOption{sdktrace.WithBatcher(spans), sdktrace.WithResource(res)}
	if os.Getenv("OTEL_TRACES_SAMPLER") == "" { // an option would win over the variable
		options = append(options, sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(tracedShare))))
	}
	traces := sdktrace.NewTracerProvider(options...)
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metrics)), sdkmetric.WithResource(res))
	otel.SetTracerProvider(traces)
	otel.SetMeterProvider(meters)

	return func() {
		ctx, cancel := context.WithTimeout(ctx, flushLimit)
		defer cancel()
		// The numbers first: a job has only this moment for them
		for _, shutdown := range []func(context.Context) error{meters.Shutdown, traces.Shutdown} {
			if err := shutdown(ctx); err != nil {
				otel.Handle(err)
			}
		}
	}
}

// seconds is a histogram from a lookup in the cache to a chat with waiting for the model.
func seconds(name, description string) metric.Float64Histogram {
	h, _ := meter.Float64Histogram(name, metric.WithUnit("s"), metric.WithDescription(description),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300))
	return h
}

func fail(span trace.Span, err error) {
	span.SetStatus(codes.Error, Safe(err))
}
