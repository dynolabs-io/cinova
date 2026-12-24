package telemetry

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestACallerCannotFillTheLogWithAnID(t *testing.T) {
	var written bytes.Buffer
	before := log.Logger
	log.Logger = zerolog.New(&written)
	t.Cleanup(func() { log.Logger = before })

	h := middleware.RequestID(Requests(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	for sent, want := range map[string]string{
		"id-of-the-gateway":       "id-of-the-gateway",
		strings.Repeat("x", 5000): strings.Repeat("x", 100),
	} {
		written.Reset()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(middleware.RequestIDHeader, sent)
		h.ServeHTTP(httptest.NewRecorder(), r)
		var line struct {
			ID string `json:"request_id"`
		}
		if err := json.Unmarshal(written.Bytes(), &line); err != nil || line.ID != want {
			t.Errorf("%d characters sent, %d in the log, error %v", len(sent), len(line.ID), err)
		}
	}
}
