// Package telemetrytest has a collector for tests: it takes OTLP over gRPC and keeps everything.
package telemetrytest

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"

	metricsv1 "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Collector is a running collector. URL is for OTEL_EXPORTER_OTLP_ENDPOINT.
type Collector struct {
	URL string

	mu       sync.Mutex
	received []proto.Message
}

// Start runs a collector until the test ends.
func Start(t testing.TB) *Collector {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &Collector{URL: "http://" + listener.Addr().String()}
	server := grpc.NewServer()
	tracev1.RegisterTraceServiceServer(server, traces{c: c})
	metricsv1.RegisterMetricsServiceServer(server, metrics{c: c})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return c
}

type traces struct {
	tracev1.UnimplementedTraceServiceServer
	c *Collector
}

func (s traces) Export(_ context.Context, r *tracev1.ExportTraceServiceRequest) (*tracev1.ExportTraceServiceResponse, error) {
	s.c.keep(r)
	return &tracev1.ExportTraceServiceResponse{}, nil
}

type metrics struct {
	metricsv1.UnimplementedMetricsServiceServer
	c *Collector
}

func (s metrics) Export(_ context.Context, r *metricsv1.ExportMetricsServiceRequest) (*metricsv1.ExportMetricsServiceResponse, error) {
	s.c.keep(r)
	return &metricsv1.ExportMetricsServiceResponse{}, nil
}

func (c *Collector) keep(m proto.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.received = append(c.received, m)
}

// Text is everything that came, as JSON.
func (c *Collector) Text(t testing.TB) string {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	var out bytes.Buffer
	for _, m := range c.received {
		raw, err := protojson.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Compact(&out, raw); err != nil { // protojson puts spaces at random
			t.Fatal(err)
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// Spans counts the spans by name.
func (c *Collector) Spans() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	names := map[string]int{}
	for _, m := range c.received {
		r, _ := m.(*tracev1.ExportTraceServiceRequest)
		for _, resource := range r.GetResourceSpans() {
			for _, scope := range resource.GetScopeSpans() {
				for _, span := range scope.GetSpans() {
					names[span.GetName()]++
				}
			}
		}
	}
	return names
}

// Values are the last values of a counter or gauge by its attributes, as in "mode=full outcome=done".
func (c *Collector) Values(metric string) map[string]float64 {
	values := map[string]float64{}
	c.each(metric, func(m *metricspb.Metric) {
		for _, p := range append(m.GetSum().GetDataPoints(), m.GetGauge().GetDataPoints()...) {
			values[labels(p.GetAttributes())] = number(p)
		}
	})
	return values
}

// Histogram is how often something was measured, and the sum of it.
type Histogram struct {
	Count  uint64
	Sum    float64
	Bounds []float64
}

// Histograms are the last values of a histogram by its attributes.
func (c *Collector) Histograms(metric string) map[string]Histogram {
	values := map[string]Histogram{}
	c.each(metric, func(m *metricspb.Metric) {
		for _, p := range m.GetHistogram().GetDataPoints() {
			values[labels(p.GetAttributes())] = Histogram{p.GetCount(), p.GetSum(), p.GetExplicitBounds()}
		}
	})
	return values
}

// each calls do with everything that came for a metric, in its order.
func (c *Collector) each(metric string, do func(*metricspb.Metric)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, message := range c.received {
		r, _ := message.(*metricsv1.ExportMetricsServiceRequest)
		for _, resource := range r.GetResourceMetrics() {
			for _, scope := range resource.GetScopeMetrics() {
				for _, m := range scope.GetMetrics() {
					if m.GetName() == metric {
						do(m)
					}
				}
			}
		}
	}
}

func number(p *metricspb.NumberDataPoint) float64 {
	if v, ok := p.GetValue().(*metricspb.NumberDataPoint_AsInt); ok {
		return float64(v.AsInt)
	}
	return p.GetAsDouble()
}

func labels(attributes []*commonpb.KeyValue) string {
	out := make([]string, 0, len(attributes))
	for _, a := range attributes {
		out = append(out, a.GetKey()+"="+a.GetValue().GetStringValue())
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}
