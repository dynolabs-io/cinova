package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
)

func TestWithoutTheCacheNobodyIsRefused(t *testing.T) {
	cache := valkey(t)
	must(t, cache.Close())
	served := 0
	h := Costly(cache, "chat")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
	for range 31 {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		h.ServeHTTP(httptest.NewRecorder(), r.WithContext(auth.WithOwner(r.Context(), "account", "", false)))
	}
	if served != 31 {
		t.Errorf("%d of 31 requests were served", served)
	}
}
