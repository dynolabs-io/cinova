package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dynolabs-io/cinova/backend/internal/telemetry/telemetrytest"
)

// TestMain lets a test start this binary as the API itself.
func TestMain(m *testing.M) {
	if os.Getenv("RUN_AS_API") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// api is a running API with a database schema of its own.
type api struct {
	url     string
	db      *pgx.Conn
	process *exec.Cmd
	out     bytes.Buffer // standard output, to be read after stop
	err     bytes.Buffer
}

// startAPI needs disposable databases in TEST_DATABASE_URL and TEST_REDIS_URL.
func startAPI(t testing.TB, model http.HandlerFunc, settings ...string) *api {
	t.Helper()
	dsn, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dsn == "" || redisURL == "" {
		t.Skip("TEST_DATABASE_URL or TEST_REDIS_URL is not set")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	must(t, err)
	schema := "api_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = db.Exec(ctx, `CREATE SCHEMA `+schema+`; SET search_path TO `+schema)
	must(t, err)
	t.Cleanup(func() {
		_, err := db.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		must(t, err)
		_ = db.Close(ctx)
	})
	address, err := url.Parse(dsn)
	must(t, err)
	q := address.Query()
	q.Set("search_path", schema)
	address.RawQuery = q.Encode()

	cache, err := url.Parse(redisURL)
	must(t, err)
	cache.Path = "/9" // the tests of other packages use the first one at the same time

	gateway := httptest.NewServer(model)
	t.Cleanup(gateway.Close)
	free, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	_, port, _ := net.SplitHostPort(free.Addr().String())
	must(t, free.Close())

	program, err := os.Executable()
	must(t, err)
	a := &api{url: "http://127.0.0.1:" + port, db: db, process: exec.Command(program)}
	a.process.Env = append(os.Environ(), append([]string{"RUN_AS_API=1", "PORT=" + port, "DATABASE_URL=" + address.String(),
		"REDIS_URL=" + cache.String(), "JWT_SECRET=for-this-test-only", "AXON_URL=" + gateway.URL}, settings...)...)
	a.process.Stdout, a.process.Stderr = &a.out, &a.err
	must(t, a.process.Start())
	t.Cleanup(func() { _ = a.process.Process.Kill() })
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get(a.url + "/readyz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return a
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the API does not start")
		}
	}
}

// ask sends a request and returns the status and the answer.
func (a *api) ask(t testing.TB, method, path, token, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, a.url+path, strings.NewReader(body))
	must(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	must(t, err)
	var answer map[string]any
	_ = json.Unmarshal(raw, &answer)
	return resp.StatusCode, answer
}

// stop ends the API as Kubernetes does, and returns how long it took.
func (a *api) stop(t testing.TB) time.Duration {
	t.Helper()
	start := time.Now()
	must(t, a.process.Process.Signal(syscall.SIGTERM))
	if err := a.process.Wait(); err != nil {
		t.Errorf("the API ended with %v: %s", err, a.err.String())
	}
	if a.err.Len() > 0 {
		t.Errorf("standard error has text that no program reads: %s", a.err.String())
	}
	return time.Since(start)
}

// lines are the lines of the log. Each must be one JSON object with a time, a level and a message.
func (a *api) lines(t testing.TB) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(a.out.String()), "\n") {
		var l map[string]any
		if err := json.Unmarshal([]byte(line), &l); err != nil || l["time"] == nil || l["level"] == nil || l["message"] == nil {
			t.Errorf("not a JSON line with time, level and message: %s", line)
		}
		out = append(out, l)
	}
	return out
}

// echo is a model that repeats what it was asked, as a real one does.
func echo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stream   bool
		Messages []struct{ Content string }
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	asked := req.Messages[len(req.Messages)-1].Content
	content := asked
	if !strings.Contains(asked, "nonsense") {
		answer, _ := json.Marshal(map[string]any{"title": asked, "reply": asked, "explanation": asked})
		content = string(answer)
	}
	text, _ := json.Marshal(content)
	if req.Stream {
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", text)
		if strings.Contains(asked, "breaks") {
			fmt.Fprintf(w, "data: {\"error\":{\"type\":\"overloaded_error\",\"message\":%s}}\n\n", text)
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		return
	}
	fmt.Fprintf(w, `{"choices":[{"message":{"content":%s}}]}`, text)
}

// Everything that is typed or names a person here has the word "zebra" in it, and the answers give
// the IDs. None of it may be in the log, a span or a metric, also when the database fails.
func TestTheAPITellsWhatItDoesAndNothingAboutThePerson(t *testing.T) {
	collector := telemetrytest.Start(t)
	a := startAPI(t, echo, "LOG_LEVEL=debug", "OTEL_TRACES_SAMPLER=always_on", "OTEL_EXPORTER_OTLP_ENDPOINT="+collector.URL)

	// Without a film the chat does not ask the model for a stream
	_, err := a.db.Exec(context.Background(), `INSERT INTO titles (media_type, tmdb_id, title, cinova_score) VALUES ('movie', 8, 'Heat', 80)`)
	must(t, err)

	_, anonymous := a.ask(t, "POST", "/api/v1/auth/anonymous", "", `{"device_id":"zebra-device"}`)
	_, account := a.ask(t, "POST", "/api/v1/auth/signup", "", fmt.Sprintf(
		`{"email":"zebra@example.org","password":"zebra-password","display_name":"Zebra","session_uuid":%q}`, anonymous["user_id"]))
	secrets := []string{"zebra"}
	for _, answer := range []map[string]any{anonymous, account} {
		for _, key := range []string{"user_id", "access_token", "refresh_token"} {
			value, _ := answer[key].(string)
			if value == "" {
				t.Fatalf("no %s in the answer", key)
			}
			secrets = append(secrets, value)
		}
	}
	token := secrets[5]

	person := []struct{ method, path, body string }{
		{"GET", "/api/v1/search?q=zebra+films", ""},
		{"GET", "/api/v1/search?q=zebra+nonsense", ""},
		{"POST", "/api/v1/me/chat", `{"message":"zebra chat","conv_id":"zebra-1"}`},
		{"POST", "/api/v1/me/chat", `{"message":"zebra nonsense","conv_id":"zebra-1"}`},
		{"POST", "/api/v1/me/chat/stream", `{"message":"zebra stream","conv_id":"zebra-1"}`},
		{"POST", "/api/v1/me/chat/stream", `{"message":"zebra nonsense","conv_id":"zebra-1"}`},
		{"POST", "/api/v1/me/chat/stream", `{"message":"zebra breaks","conv_id":"zebra-1"}`},
		{"GET", "/api/v1/me/chat/sessions/zebra-1/messages", ""},
		{"POST", "/api/v1/me/push-token", `{"token":"ExponentPushToken[zebra]","platform":"ios","country":"US"}`},
		{"DELETE", "/api/v1/me/push-token", `{"token":"ExponentPushToken[zebra]"}`},
		{"POST", "/api/v1/me/save", `{"tmdb_id":1,"media_type":"movie"}`},
		{"POST", "/api/v1/me/rate", `{"tmdb_id":1,"media_type":"movie","score":7}`},
		{"GET", "/api/v1/me/watchlist", ""},
		{"GET", "/api/v1/me/scoring-profile", ""},
		{"GET", "/api/v1/recommend", ""},
		{"GET", "/api/v1/movie/7?country=zebra", ""},
		{"GET", "/api/v1/popular?country=zebra", ""},
		{"GET", "/zebra/path?zebra=zebra", ""},
		{"ZEBRA", "/api/v1/popular", ""},
	}
	for _, p := range person {
		if status, _ := a.ask(t, p.method, p.path, token, p.body); status >= http.StatusInternalServerError {
			t.Errorf("%s %s: status %d", p.method, p.path, status)
		}
	}
	// The same again with a database that refuses every statement
	_, err = a.db.Exec(context.Background(), `DROP TABLE titles, user_titles, push_devices, chat_messages, scoring_profiles CASCADE`)
	must(t, err)
	for _, p := range person {
		a.ask(t, p.method, p.path, token, p.body)
	}
	a.stop(t)

	received := collector.Text(t)
	for _, secret := range secrets {
		for name, text := range map[string]string{"the log": a.out.String(), "a span or metric": received} {
			if i := strings.Index(strings.ToLower(text), strings.ToLower(secret)); i >= 0 {
				t.Errorf("%s has %q: %s", name, secret, text[max(i-200, 0):min(i+100, len(text))])
			}
		}
	}

	traced := map[string]bool{}
	for _, line := range a.lines(t) {
		id, _ := line["trace_id"].(string)
		if line["message"] == "request" {
			traced[fmt.Sprint(line["method"], " ", line["route"], " ", line["status"])] = len(id) == 32
		}
		atStart := strings.HasPrefix(fmt.Sprint(line["message"]), "temporal: address not configured")
		if (line["level"] == "error" || line["level"] == "warn") && id == "" && !atStart {
			t.Errorf("a line about a failure without its trace: %v", line)
		}
	}
	for _, want := range []string{
		"GET /api/v1/search 200", "POST /api/v1/me/chat 200", "GET /api/v1/me/chat/sessions/{conv_id}/messages 200",
		"POST /api/v1/me/push-token 200", "POST /api/v1/me/push-token 500", "GET /api/v1/movie/{id} 404", "GET unmatched 404", "_OTHER unmatched 405",
	} {
		if !traced[want] {
			t.Errorf("no line with a trace for %q in %v", want, traced)
		}
	}

	spans := collector.Spans()
	for _, want := range []string{"GET /api/v1/search", "GET /api/v1/me/chat/sessions/{conv_id}/messages", "model search", "model chat", "POST 127.0.0.1", "postgresql"} {
		if spans[want] == 0 {
			t.Errorf("no span %q in %v", want, spans)
		}
	}
	if spans["GET /readyz"]+spans["GET unmatched"] != 2 {
		t.Errorf("the probes are traced: %v", spans)
	}
	for _, m := range [][2]string{
		{"http.server.request.duration", "http.request.method=GET http.response.status_class=5xx http.route=/api/v1/me/watchlist"},
		{"http.server.request.duration", "cinova.cache=MISS http.request.method=GET http.response.status_class=2xx http.route=/api/v1/search"},
		{"http.server.request.duration", "cinova.cache=MISS http.request.method=GET http.response.status_class=2xx http.route=/api/v1/recommend"},
		{"cinova.model.call.duration", "kind=search outcome=200"},
		{"cinova.model.call.duration", "kind=chat outcome=200"},
	} {
		if values := collector.Histograms(m[0]); values[m[1]].Count == 0 {
			t.Errorf("%s: no value for %q in %v", m[0], m[1], values)
		}
	}
	if broken := collector.Histograms("cinova.model.call.duration")["kind=chat outcome=broken"].Count; broken != 1 {
		t.Errorf("%d answers are counted as broken off, want the one that did", broken)
	}
	if most := collector.Values("db.client.connection.max")[""]; most != 20 {
		t.Errorf("the pool has a place for %v connections", most)
	}
	for _, want := range []string{`"stringValue":"cinova-api"`, "service.instance.id", "$1"} {
		if !strings.Contains(received, want) {
			t.Errorf("%s was not sent", want)
		}
	}
}

// All times are seconds. The model takes one of them and answers one call at a time, so that one of
// two searches waits for the other.
func TestTheTimesAreSeconds(t *testing.T) {
	collector := telemetrytest.Start(t)
	a := startAPI(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Second)
		echo(w, r)
	}, "AXON_MAX_CALLS=1", "OTEL_EXPORTER_OTLP_ENDPOINT="+collector.URL)
	_, anonymous := a.ask(t, "POST", "/api/v1/auth/anonymous", "", `{"device_id":"phone"}`)
	begin := time.Now()
	var searches sync.WaitGroup
	for _, q := range []string{"heists", "trains"} {
		searches.Add(1)
		go func() {
			defer searches.Done()
			req, err := http.NewRequest("GET", a.url+"/api/v1/search?q="+q, nil)
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Authorization", fmt.Sprint("Bearer ", anonymous["access_token"]))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			if _ = resp.Body.Close(); resp.StatusCode != http.StatusOK {
				t.Errorf("status %d", resp.StatusCode)
			}
		}()
	}
	searches.Wait()
	took := time.Since(begin).Seconds()
	a.stop(t)
	for _, m := range []struct {
		metric, labels string
		least, most    float64
	}{
		{"http.server.request.duration", "cinova.cache=MISS http.request.method=GET http.response.status_class=2xx http.route=/api/v1/search", 2.5, 2 * took},
		{"cinova.model.call.duration", "kind=search outcome=200", 2.5, 2 * took},
		{"cinova.model.slot.wait", "", 0.5, took - 1},
	} {
		got := collector.Histograms(m.metric)[m.labels]
		if got.Count != 2 || got.Sum < m.least || got.Sum > m.most {
			t.Errorf("%s: %d in %v s, want 2 in %v to %v s", m.metric, got.Count, got.Sum, m.least, m.most)
		}
		if bounds := "[0.005 0.01 0.025 0.05 0.1 0.25 0.5 1 2.5 5 10 30 60 120 300]"; fmt.Sprint(got.Bounds) != bounds {
			t.Errorf("%s has the bounds %v", m.metric, got.Bounds)
		}
	}
}

func TestOneTraceInFourIsKept(t *testing.T) {
	collector := telemetrytest.Start(t)
	a := startAPI(t, echo, "OTEL_EXPORTER_OTLP_ENDPOINT="+collector.URL)
	for range 200 {
		a.ask(t, "GET", "/api/v1/popular", "", "")
	}
	a.stop(t)
	if n := collector.Spans()["GET /api/v1/popular"]; n < 20 || n > 80 {
		t.Errorf("%d of 200 requests are traced, want about 50", n)
	}
	measured := uint64(0)
	for _, h := range collector.Histograms("http.server.request.duration") {
		measured += h.Count
	}
	if measured != 200 {
		t.Errorf("%d of 200 requests are measured", measured)
	}
}

// Without the address of a collector there is no trace, and no word about it in the log.
func TestTheAPIIsQuietWithoutACollector(t *testing.T) {
	a := startAPI(t, echo)
	a.ask(t, "GET", "/api/v1/popular", "", "")
	a.stop(t)
	requests := 0
	for _, line := range a.lines(t) {
		if line["message"] == "request" {
			requests++
		}
		if line["trace_id"] != nil || line["level"] == "warn" && !strings.HasPrefix(fmt.Sprint(line["message"]), "temporal: address not configured") {
			t.Errorf("unexpected line: %v", line)
		}
	}
	if requests != 1 {
		t.Errorf("%d request lines, want 1: the probes have none", requests)
	}
}

// A collector that takes the connection and never answers must not be noticed by anybody, also when
// there are more spans than the queue has places for.
func TestACollectorThatHangsDelaysNothing(t *testing.T) {
	hanging, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = hanging.Close() })
	go func() {
		for {
			conn, err := hanging.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
		}
	}()
	begin := time.Now()
	a := startAPI(t, echo, "OTEL_TRACES_SAMPLER=always_on", "OTEL_BSP_MAX_QUEUE_SIZE=10", "OTEL_BSP_MAX_EXPORT_BATCH_SIZE=5",
		"OTEL_BSP_SCHEDULE_DELAY=10", "OTEL_METRIC_EXPORT_INTERVAL=100", "OTEL_EXPORTER_OTLP_ENDPOINT=http://"+hanging.Addr().String())
	if took := time.Since(begin); took > 30*time.Second {
		t.Errorf("the start took %s", took)
	}
	slowest := time.Duration(0)
	for range 100 {
		start := time.Now()
		if status, _ := a.ask(t, "GET", "/api/v1/popular", "", ""); status != http.StatusOK {
			t.Fatalf("status %d", status)
		}
		slowest = max(slowest, time.Since(start))
	}
	if slowest > 2*time.Second {
		t.Errorf("a request took %s", slowest)
	}
	if took := a.stop(t); took > 8*time.Second {
		t.Errorf("the end took %s", took)
	}
	if n := strings.Count(a.out.String(), "traces or metrics are lost"); n != 1 {
		t.Errorf("the log says %d times that the collector does not answer, want once", n)
	}
}
