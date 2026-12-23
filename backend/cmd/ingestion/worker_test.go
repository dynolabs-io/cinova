package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthHandler(t *testing.T) {
	var down error
	h := healthHandler(func(context.Context) error { return down })
	status := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code
	}
	if status("/healthz") != 200 || status("/readyz") != 200 {
		t.Error("a worker that reaches Temporal must be healthy and ready")
	}
	down = errors.New("connection refused")
	if status("/healthz") != 200 || status("/readyz") != 503 {
		t.Error("a worker that lost Temporal must stay healthy, but not ready")
	}
}
