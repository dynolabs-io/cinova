package main

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

// The model is not asked without an end, on whichever way a person asks it.
func TestCostlyRequestsAreLimited(t *testing.T) {
	var asked atomic.Int64
	a := startAPI(t, func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		echo(w, r)
	})
	arrive := func(path, body string) string {
		t.Helper()
		status, answer := a.ask(t, http.MethodPost, "/api/v1/auth/"+path, "", body)
		if status != http.StatusCreated {
			t.Fatalf("%s: status %d", path, status)
		}
		return answer["access_token"].(string)
	}
	guest := func() string { return arrive("anonymous", "{}") }
	account := func() string {
		return arrive("signup", `{"email":"`+uuid.NewString()+`@example.com","password":"right password"}`)
	}
	send := func(token, path, body string, want int) {
		t.Helper()
		if status, _ := a.ask(t, http.MethodPost, "/api/v1/me"+path, token, body); status != want {
			t.Fatalf("%s: status %d, want %d", path, status, want)
		}
	}
	one := guest()
	for _, people := range [][2]string{{one, guest()}, {account(), account()}} {
		start := asked.Load()
		for i := range 30 {
			send(people[0], []string{"/chat", "/chat/stream"}[i%2], `{"message":"heist"}`, http.StatusOK)
		}
		before := asked.Load()
		if before < start+30 {
			t.Fatalf("30 messages, the model was asked %d times", before-start)
		}
		send(people[0], "/chat", `{"message":"heist"}`, http.StatusTooManyRequests)
		send(people[0], "/chat/stream", `{"message":"heist"}`, http.StatusTooManyRequests)
		if asked.Load() != before {
			t.Error("the model was asked after the limit")
		}
		send(people[1], "/chat", `{"message":"heist"}`, http.StatusOK)
	}

	// Nor with a book instead of a message
	writer := guest()
	before := asked.Load()
	for _, path := range []string{"/chat", "/chat/stream"} {
		send(writer, path, `{"message":"`+strings.Repeat("ü", 501)+`"}`, http.StatusBadRequest)
		send(writer, path, `{"message":""}`, http.StatusBadRequest)
	}
	if asked.Load() != before {
		t.Error("the model was asked for a message that is refused")
	}
	send(writer, "/chat", `{"message":"`+strings.Repeat("ü", 500)+`"}`, http.StatusOK)

	// Recordings have a count of their own. No provider is set up here: 503
	for range 30 {
		send(one, "/stt", "", http.StatusServiceUnavailable)
	}
	send(one, "/stt", "", http.StatusTooManyRequests)
}
