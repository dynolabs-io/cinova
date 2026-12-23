package axon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRepeatsWhenBusy(t *testing.T) {
	var calls, marks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if string(b) != "question" {
			t.Errorf("call %d has body %q", calls.Load(), b)
		}
		if n := calls.Add(1); n <= 2 {
			w.Header().Set("Retry-After", strconv.Itoa(int(n-1))) // 0, then 1 second
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("answer"))
	}))
	defer srv.Close()
	tr := NewTransport(1, time.Minute, func(context.Context) { marks.Add(1) })
	var pauses []int
	tr.pause = func(attempt int) time.Duration { pauses = append(pauses, attempt); return time.Millisecond }

	resp, err := (&http.Client{Transport: tr}).Post(srv.URL, "text/plain", strings.NewReader("question"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(b) != "answer" || calls.Load() != 3 || marks.Load() != 3 || len(pauses) != 2 {
		t.Errorf("answer %q after %d calls, %d marks, pauses %v", b, calls.Load(), marks.Load(), pauses)
	}
	if len(tr.slots) != 0 {
		t.Error("a place is still taken")
	}
}

func TestGivesUp(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	tr := NewTransport(1, time.Minute, nil)
	tr.pause = func(int) time.Duration { return 0 }
	resp, err := (&http.Client{Transport: tr}).Get(srv.URL)
	if err != nil || resp.StatusCode != http.StatusTooManyRequests || calls.Load() != maxRetries+1 {
		t.Fatalf("%v, %v after %d calls", resp, err, calls.Load())
	}
	_ = resp.Body.Close()

	tr.pause = func(int) time.Duration { return time.Hour }
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if _, err := (&http.Client{Transport: tr}).Do(req); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("did not stop with its context: %v", err)
	}
	if len(tr.slots) != 0 {
		t.Error("a place is still taken")
	}
}

func TestRepeatsOnlyWhatCanHelp(t *testing.T) {
	for status, want := range map[int]int32{http.StatusServiceUnavailable: 1, http.StatusBadGateway: 2, http.StatusBadRequest: 1} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(status)
		}))
		tr := NewTransport(1, time.Minute, nil)
		tr.pause = func(int) time.Duration { return 0 }
		resp, err := (&http.Client{Transport: tr}).Get(srv.URL)
		if err != nil || resp.StatusCode != status || calls.Load() != want {
			t.Errorf("status %d: %v, %v after %d calls, want %d", status, resp, err, calls.Load(), want)
		} else {
			_ = resp.Body.Close()
		}
		srv.Close()
	}
}

func TestDoesNotWaitForAUsedUpQuota(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	tr := NewTransport(1, time.Minute, nil)
	tr.pause = func(int) time.Duration { return 0 }
	resp, err := (&http.Client{Transport: tr, Timeout: 5 * time.Second}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || calls.Load() != 1 {
		t.Errorf("status %d after %d calls", resp.StatusCode, calls.Load())
	}
}

func TestOneCallAtATime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("x")) }))
	defer srv.Close()
	client := &http.Client{Transport: NewTransport(1, time.Minute, nil)}
	first, err := client.Get(srv.URL) // an answer that is still being read
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if _, err := client.Do(req); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a second call ran: %v", err)
	}
	_ = first.Body.Close()
	second, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Body.Close()
}

func TestLimitIsForTheCallAlone(t *testing.T) {
	const limit = 200 * time.Millisecond
	slow := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			<-slow
		}
		_, _ = w.Write([]byte("answer"))
	}))
	defer srv.Close()
	defer close(slow) // before the server, which waits for its answers
	client := &http.Client{Transport: NewTransport(1, limit, func(context.Context) { time.Sleep(2 * limit) })}
	resp, err := client.Get(srv.URL) // waits longer than the limit
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(b) != "answer" || err != nil {
		t.Errorf("answer %q, %v", b, err)
	}
	if _, err := client.Get(srv.URL + "/slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a call without end: %v", err)
	}
}

func TestPausesGrow(t *testing.T) {
	tr := NewTransport(1, time.Minute, nil)
	for attempt, limit := range []time.Duration{1, 2, 4, 8, 16, 32, 60} {
		if p := tr.pause(attempt); p < limit*time.Second/2 || p > limit*time.Second {
			t.Errorf("pause %d is %s", attempt, p)
		}
	}
}
