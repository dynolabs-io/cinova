package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/store"
	"github.com/dynolabs-io/cinova/backend/internal/telemetry/telemetrytest"
)

// TestMain lets a test start this binary as a job.
func TestMain(m *testing.M) {
	if os.Getenv("RUN_AS_JOB") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// runJob runs a job for a catalogue with one film without a synopsis. It returns the exit code and
// the lines of the log, each of which must be JSON. It needs disposable databases in
// TEST_DATABASE_URL and TEST_REDIS_URL.
func runJob(t *testing.T, mode string, settings ...string) (int, []map[string]any) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dsn, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dsn == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL or TEST_REDIS_URL is not set")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	must(err)
	schema := "job_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = db.Exec(ctx, `CREATE SCHEMA `+schema)
	must(err)
	defer func() {
		_, err := db.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		must(err)
		_ = db.Close(ctx)
	}()
	address, err := url.Parse(dsn)
	must(err)
	q := address.Query()
	q.Set("search_path", schema)
	address.RawQuery = q.Encode()
	pg, err := store.NewPostgresStore(ctx, address.String())
	must(err)
	defer pg.Close()
	must(graph.NewRepository(pg.Pool()).UpsertMovie(ctx, &models.Movie{TMDBID: 1, Title: "Heat", Overview: "Thieves"}))

	cache, err := url.Parse(redisURL)
	must(err)
	cache.Path = "/10" // the tests of other packages use the first one at the same time

	program, err := os.Executable()
	must(err)
	job := exec.Command(program, "--mode", mode, "--media-type", "movie")
	job.Env = append(os.Environ(), append([]string{"RUN_AS_JOB=1", "DATABASE_URL=" + address.String(), "REDIS_URL=" + cache.String(),
		"JWT_SECRET=for-this-test-only", "AXON_URL=http://127.0.0.1:1", "OTEL_TRACES_SAMPLER=always_on"}, settings...)...)
	var out, other bytes.Buffer
	job.Stdout, job.Stderr = &out, &other
	_ = job.Run()
	if other.Len() > 0 {
		t.Errorf("standard error has text that no program reads: %s", other.String())
	}
	var lines []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var l map[string]any
		if err := json.Unmarshal([]byte(line), &l); err != nil || l["time"] == nil || l["level"] == nil || l["message"] == nil {
			t.Errorf("not a JSON line with time, level and message: %s", line)
		}
		lines = append(lines, l)
	}
	return job.ProcessState.ExitCode(), lines
}

// The numbers of a job are there after its end, also when it failed: stopOn ends the process.
func TestAJobReportsHowItEnded(t *testing.T) {
	status := http.StatusServiceUnavailable
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"results\":[{\"tmdb_id\":1,\"cinova_synopsis\":\"Thieves.\"}]}"}}]}`))
	}))
	defer model.Close()

	collector := telemetrytest.Start(t)
	if code, _ := runJob(t, "enrich-only", "AXON_URL="+model.URL, "OTEL_EXPORTER_OTLP_ENDPOINT="+collector.URL); code != exitFinal {
		t.Errorf("the model is down: exit code %d, want %d", code, exitFinal)
	}
	for metric, want := range map[string]string{
		"cinova.job.duration":        "mode=enrich-only outcome=failed",
		"cinova.job.titles":          "mode=enrich-only outcome=failed",
		"cinova.model.call.duration": "kind=enrichment outcome=503",
	} {
		if values := collector.Values(metric); values[want] == 0 {
			t.Errorf("%s: no value for %q in %v", metric, want, values)
		}
	}
	if values := collector.Values("cinova.job.last_success.timestamp"); len(values) != 0 {
		t.Errorf("a failed run counts as a success: %v", values)
	}

	status, collector = http.StatusOK, telemetrytest.Start(t)
	if code, _ := runJob(t, "enrich-only", "AXON_URL="+model.URL, "OTEL_EXPORTER_OTLP_ENDPOINT="+collector.URL); code != 0 {
		t.Errorf("exit code %d", code)
	}
	if values := collector.Values("cinova.job.titles"); values["mode=enrich-only outcome=done"] != 1 || values["mode=enrich-only outcome=failed"] != 0 {
		t.Errorf("titles: %v, want one that is done", values)
	}
	last := time.Unix(int64(collector.Values("cinova.job.last_success.timestamp")["mode=enrich-only"]), 0)
	if age := time.Since(last); age > time.Minute {
		t.Errorf("the last success is %s ago", age)
	}
	if collector.Spans()["model enrichment"] != 1 || !strings.Contains(collector.Text(t), `"stringValue":"cinova-ingestion"`) {
		t.Errorf("spans: %v", collector.Spans())
	}
}

func TestTheAssessmentIsJSON(t *testing.T) {
	code, lines := runJob(t, "assess")
	reports := 0
	for _, l := range lines {
		if report, _ := l["report"].(map[string]any); report["Sampled"] != nil {
			reports++
		}
	}
	if code != 0 || reports != 2 {
		t.Errorf("exit code %d, %d reports in %v, want films and shows", code, reports, lines)
	}
}

// A collector that takes the connection and never answers must not keep a job, or fail it.
func TestAJobDoesNotWaitForACollectorThatHangs(t *testing.T) {
	hanging, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hanging.Close()
	start := time.Now()
	code, lines := runJob(t, "assess", "OTEL_EXPORTER_OTLP_ENDPOINT=http://"+hanging.Addr().String())
	if took := time.Since(start); code != 0 || took > 20*time.Second {
		t.Errorf("exit code %d after %s", code, took)
	}
	lost := 0
	for _, l := range lines {
		if l["message"] == "traces or metrics are lost, the program goes on" {
			lost++
		}
	}
	if lost != 1 {
		t.Errorf("%d lines about the collector, want one", lost)
	}

	// Nor an address without http://
	code, lines = runJob(t, "assess", "OTEL_EXPORTER_OTLP_ENDPOINT="+hanging.Addr().String())
	if code != 0 || !strings.Contains(fmt.Sprint(lines), "parse url") {
		t.Errorf("exit code %d, and nothing about the address: %v", code, lines)
	}
}
