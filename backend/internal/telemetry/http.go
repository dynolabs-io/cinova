package telemetry

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

var (
	requestSeconds = seconds("http.server.request.duration", "Requests, by the pattern of their route")
	modelSeconds   = seconds("cinova.model.call.duration", "Calls to the model until the whole answer is there, with waiting and repeating")
	slotSeconds    = seconds("cinova.model.slot.wait", "How long calls to the model waited for AXON_MAX_CALLS")

	methods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}
)

// Requests traces, measures and logs each request. It names the pattern of the route and never
// the path, which can hold the ID of a conversation. It must run before chi's Recoverer.
func Requests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" { // the probes come every few seconds
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		ctx, span := tracer.Start(r.Context(), "request", trace.WithSpanKind(trace.SpanKindServer))
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			method := r.Method
			if !slices.Contains(methods, method) { // a client can send any word
				method = "_OTHER"
			}
			route, status := "unmatched", cmp.Or(ww.Status(), http.StatusOK)
			class := strconv.Itoa(status/100) + "xx"
			if rc := chi.RouteContext(ctx); rc != nil {
				route = cmp.Or(rc.RoutePattern(), route)
			}
			if status >= http.StatusInternalServerError && errors.Is(ctx.Err(), context.Canceled) {
				// The person left, and what failed because of that is no failure of ours. A class of its own,
				// because people also leave when we are too slow.
				status, class = 499, "499"
			}

			span.SetName(method + " " + route)
			span.SetAttributes(semconv.HTTPRequestMethodKey.String(method), semconv.HTTPRoute(route), semconv.HTTPResponseStatusCode(status))
			if status >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, "")
			}
			span.End()

			labels := []attribute.KeyValue{
				semconv.HTTPRequestMethodKey.String(method), semconv.HTTPRoute(route),
				attribute.String("http.response.status_class", class),
			}
			if cache := ww.Header().Get("X-Cache"); cache != "" {
				labels = append(labels, attribute.String("cinova.cache", cache))
			}
			requestSeconds.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(labels...))

			id := middleware.GetReqID(ctx) // a caller can send one of any length; ours stay below 100
			log.Info().Ctx(ctx).Str("method", method).Str("route", route).
				Str("request_id", id[:min(len(id), 100)]).
				Int("status", status).Int("bytes", ww.BytesWritten()).
				Dur("duration", time.Since(start)).Msg("request")
		}()
		next.ServeHTTP(ww, middleware.WithLogEntry(r.WithContext(ctx), panicLog{ctx}))
	})
}

// panicLog makes chi's Recoverer log a panic as one line, and not as coloured text.
type panicLog struct{ ctx context.Context }

func (p panicLog) Panic(v any, stack []byte) {
	// Without the end of the request: a panic is a failure of ours also when the person has left.
	log.Error().Ctx(context.WithoutCancel(p.ctx)).Str("panic", safeText(fmt.Sprint(v))).Bytes("stack", stack).Msg("request panicked")
}

func (panicLog) Write(int, int, http.Header, time.Duration, any) {}

// Outgoing is the transport for a service outside: a span with its host and the status, never
// with the path or the query, which can hold what a person typed.
type Outgoing struct{}

func (Outgoing) RoundTrip(req *http.Request) (*http.Response, error) {
	_, span := tracer.Start(req.Context(), req.Method+" "+req.URL.Hostname(), trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(semconv.HTTPRequestMethodKey.String(req.Method), semconv.ServerAddress(req.URL.Hostname())))
	defer span.End()
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		fail(span, err)
		return nil, err
	}
	span.SetAttributes(semconv.HTTPResponseStatusCode(resp.StatusCode))
	if resp.StatusCode >= http.StatusBadRequest {
		span.SetStatus(codes.Error, "")
	}
	return resp, nil
}

// ModelCalls traces and measures the calls to the model through a transport. kind says what they
// are for: chat, search or enrichment. A call ends when its answer is read and closed, because a
// chat streams it.
func ModelCalls(kind string, base http.RoundTripper) http.RoundTripper {
	return modelCalls{kind, base}
}

type modelCalls struct {
	kind string
	base http.RoundTripper
}

func (m modelCalls) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	ctx, span := tracer.Start(req.Context(), "model "+m.kind)
	end := func(outcome string, err error) {
		if err != nil {
			fail(span, err)
		}
		span.SetAttributes(attribute.String("outcome", outcome))
		span.End()
		modelSeconds.Record(ctx, time.Since(start).Seconds(),
			metric.WithAttributes(attribute.String("kind", m.kind), attribute.String("outcome", outcome)))
	}
	resp, err := m.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		end(reason(ctx, err), err)
		return nil, err
	}
	resp.Body = &modelAnswer{ReadCloser: resp.Body, ctx: ctx, outcome: strconv.Itoa(resp.StatusCode), end: end}
	return resp, nil
}

type modelAnswer struct {
	io.ReadCloser
	ctx     context.Context
	outcome string
	err     error
	once    sync.Once
	end     func(outcome string, err error)
}

func (a *modelAnswer) Read(p []byte) (int, error) {
	n, err := a.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		a.outcome, a.err = reason(a.ctx, err), err
	}
	return n, err
}

func (a *modelAnswer) Close() error {
	a.once.Do(func() { a.end(a.outcome, a.err) })
	return a.ReadCloser.Close()
}

// ModelBrokeOff counts a call as broken although its status was 200, because a stream tells its
// failures inside. answer is the body of the response.
func ModelBrokeOff(answer io.Reader, err error) {
	if a, ok := answer.(*modelAnswer); ok && a.err == nil {
		a.outcome, a.err = "broken", err
	}
}

// reason puts the failure of a call into one of three words. The error alone does not tell a
// timeout: when the limit of an http.Client ends, it can also be "request canceled".
func reason(ctx context.Context, err error) string {
	var late net.Error
	deadline, limited := ctx.Deadline()
	switch {
	case limited && !time.Now().Before(deadline):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.As(err, &late) && late.Timeout():
		return "timeout"
	default:
		return "unreachable"
	}
}

// ModelSlotWaited counts how long a call waited until fewer than AXON_MAX_CALLS were under way.
func ModelSlotWaited(ctx context.Context, d time.Duration) {
	slotSeconds.Record(ctx, d.Seconds())
}
