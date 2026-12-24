package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

var (
	exported = tracetest.NewInMemoryExporter()
	reader   = sdkmetric.NewManualReader()
)

func TestMain(m *testing.M) {
	setUpLog()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exported)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	os.Exit(m.Run())
}

// logged returns what do writes into the log.
func logged(t *testing.T, do func()) string {
	t.Helper()
	var out bytes.Buffer
	before := log.Logger
	log.Logger = log.Output(&out)
	defer func() { log.Logger = before }()
	do()
	return out.String()
}

// calls returns how many calls to the model a kind has, by outcome.
func calls(t *testing.T, kind string) map[string]uint64 {
	t.Helper()
	var all metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &all); err != nil {
		t.Fatal(err)
	}
	out := map[string]uint64{}
	for _, scope := range all.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "cinova.model.call.duration" {
				continue
			}
			for _, p := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				if v, _ := p.Attributes.Value(attribute.Key("kind")); v.AsString() == kind {
					o, _ := p.Attributes.Value(attribute.Key("outcome"))
					out[o.AsString()] += p.Count
				}
			}
		}
	}
	return out
}

// A call to the model ends when its answer is read, and a failure on the way there counts.
func TestModelCallsAreCountedByTheirOutcome(t *testing.T) {
	release := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first part")
		w.(http.Flusher).Flush()
		if r.URL.Path == "/slow" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}))
	defer model.Close()
	defer close(release)
	ask := func(ctx context.Context, address string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := (&http.Client{Transport: ModelCalls("test", Outgoing{})}).Do(req)
		if err != nil {
			return err
		}
		if n := calls(t, "test")["200"]; n != 0 {
			t.Errorf("%d calls ended before their answer was read", n)
		}
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		_ = resp.Body.Close() // a second time must not count
		return err
	}

	late, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := ask(late, model.URL+"/slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("slow: %v", err)
	}
	gone, leave := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, leave)
	if err := ask(gone, model.URL+"/slow"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if err := ask(context.Background(), "http://127.0.0.1:1"); err == nil {
		t.Error("nobody listens there")
	}
	if err := ask(context.Background(), model.URL+"/"); err != nil {
		t.Error(err)
	}
	if got, want := fmt.Sprint(calls(t, "test")), "map[200:1 cancelled:1 timeout:1 unreachable:1]"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// The counters of a load are for its log and for the metric.
func TestTitlesAreCountedTwice(t *testing.T) {
	done, failed := Titles{Mode: "test", Done: true}, Titles{Mode: "test"}
	if done.Add(1) != 1 || done.Add(1) != 2 || failed.Add(1) != 1 {
		t.Error("the counter does not return its number")
	}
	var all metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &all); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, scope := range all.ScopeMetrics {
		for _, m := range scope.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == "cinova.job.titles" {
				for _, p := range sum.DataPoints {
					o, _ := p.Attributes.Value(attribute.Key("outcome"))
					got[o.AsString()] = p.Value
				}
			}
		}
	}
	if fmt.Sprint(got) != "map[done:2 failed:1]" {
		t.Errorf("got %v", got)
	}
}

func TestAPanicIsOneLineOfTheLog(t *testing.T) {
	r := chi.NewRouter()
	r.Use(Requests, middleware.Recoverer)
	r.Get("/broken/{id}", func(http.ResponseWriter, *http.Request) { panic("oh no") })
	out := logged(t, func() {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/broken/7", nil))
		if w.Code != http.StatusInternalServerError {
			t.Errorf("status %d", w.Code)
		}
	})
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines, want the panic and the request:\n%s", len(lines), out)
	}
	var panicked, request struct {
		Panic, Stack, Route, TraceID string
		Status                       int
	}
	for i, l := range []any{&panicked, &request} {
		if err := json.Unmarshal([]byte(strings.Replace(lines[i], "trace_id", "TraceID", 1)), l); err != nil {
			t.Fatal(err)
		}
	}
	if panicked.Panic != "oh no" || !strings.Contains(panicked.Stack, "telemetry_test.go") ||
		request.Route != "/broken/{id}" || request.Status != 500 || request.TraceID == "" || request.TraceID != panicked.TraceID {
		t.Errorf("got %s", out)
	}
}

// Some libraries print with a logger of their own.
func TestLibrariesLogJSON(t *testing.T) {
	out := logged(t, func() {
		Library{}.Printf(context.Background(), "%s has a problem", "pool")
		Library{}.Error("activity failed", "Attempt", 3, "Error", errors.New("get https://x.example/?q=typed"))
		_, _ = Library{}.Write([]byte("http: something\n"))
	})
	for i, want := range []string{
		`{"level":"warn","message":"redis: pool has a problem"}`,
		`{"level":"error","Attempt":3,"Error":"get https://x.example/","message":"activity failed"}`,
		`{"level":"warn","message":"http: something"}`,
	} {
		line := regexp.MustCompile(`"time":"[^"]*",`).ReplaceAllString(strings.Split(out, "\n")[i], "")
		if line != want {
			t.Errorf("got  %s\nwant %s", line, want)
		}
	}
}

func TestSafeLeavesOutWhatIsTyped(t *testing.T) {
	refused := &pgconn.PgError{Severity: "ERROR", Code: "22P02", Message: "invalid input syntax for type integer: \"typed\ntext\""}
	for want, err := range map[string]error{
		`search: Get "https://x.example/3/search": EOF`:                     fmt.Errorf("search: %w", &url.Error{Op: "Get", URL: "https://x.example/3/search?q=typed+text&key=typed", Err: io.EOF}),
		"rate: ERROR: a value was refused (SQLSTATE 22P02)":                 fmt.Errorf("rate: %w", refused),
		"ERROR: a value was refused (SQLSTATE 22P02)":                       errors.Join(refused, refused),
		"save: failed to encode args[1]: unable to encode the value":        errors.New("save: failed to encode args[1]: unable to encode \"typed\ntext\" into binary format for int4 (OID 23)"),
		`expo push: status 400: "the device" is not a registered recipient`: errors.New(`expo push: status 400: "ExponentPushToken[typed]" is not a registered recipient`),
		`ERROR: relation "titles" does not exist (SQLSTATE 42P01)`:          &pgconn.PgError{Severity: "ERROR", Code: "42P01", Message: `relation "titles" does not exist`},
	} {
		if got := Safe(err); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
		if line := logged(t, func() { log.Error().Err(err).Msg("") }); strings.Contains(line, "typed") {
			t.Errorf("the log has the text: %s", line)
		}
	}
}

// A SQL statement is shown without its values, also when it fails.
func TestQueriesShowNoValue(t *testing.T) {
	exported.Reset()
	ctx, span := tracer.Start(context.Background(), "request")
	inQuery := Queries{}.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1 FROM users WHERE email = $1", Args: []any{"typed"}})
	Queries{}.TraceQueryEnd(inQuery, nil, pgx.TraceQueryEndData{Err: &pgconn.PgError{Severity: "ERROR", Code: "22021", Message: "typed"}})
	batch := &pgx.Batch{}
	batch.Queue("INSERT INTO titles VALUES ($1)", "typed")
	inBatch := Queries{}.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: batch})
	Queries{}.TraceBatchQuery(inBatch, nil, pgx.TraceBatchQueryData{SQL: "INSERT", Args: []any{"typed"}, Err: errors.New("no place")})
	Queries{}.TraceBatchEnd(inBatch, nil, pgx.TraceBatchEndData{})
	span.End()

	// Without a trace around it a statement makes none of its own
	Queries{}.TraceQueryEnd(Queries{}.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "SELECT 2"}), nil, pgx.TraceQueryEndData{})

	spans := exported.GetSpans()
	if len(spans) != 3 {
		t.Fatalf("%d spans, want the statement, the batch and the request", len(spans))
	}
	if all := fmt.Sprintf("%+v", spans); strings.Contains(all, "typed") || !strings.Contains(all, "email = $1") {
		t.Errorf("got %s", all)
	}
	if spans[0].Status.Description != "ERROR: a value was refused (SQLSTATE 22021)" || spans[1].Status.Description != "no place" {
		t.Errorf("got %+v and %+v", spans[0].Status, spans[1].Status)
	}
}

// No line of the log may name a person or repeat a text. This looks for fields that would.
func TestNoLogFieldNamesAPerson(t *testing.T) {
	forbidden := regexp.MustCompile(`(\.(Str|Strs|Any|Interface|Stringer|Bytes)\(|[lL]og(ger)?\.\w+\(.*)"(owner|user|subject|session|conv|conversation|device|query|q|text|content|raw|body|reply|email|token|ip|remote|path)(_?id|_?uuid)?"`)
	files := 0
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		files++
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(source), "\n") {
			if forbidden.MatchString(line) {
				t.Errorf("%s:%d: %s", path, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil || files < 30 {
		t.Errorf("%d files read, %v", files, err)
	}
}
