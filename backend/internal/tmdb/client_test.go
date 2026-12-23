package tmdb

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

func TestErrorsDoNotContainTheAPIKey(t *testing.T) {
	down := errors.New("connection refused")
	for name, key := range map[string]string{"failed request": "secret-key", "invalid URL": "secret-key\n"} {
		c := NewClient(key)
		c.httpClient.Transport = failingTransport{down}
		_, err := c.GetMovieDetails(context.Background(), 949)
		if err == nil || strings.Contains(err.Error(), "secret-key") {
			t.Errorf("%s: error = %v", name, err)
		}
		if name == "failed request" && !errors.Is(err, down) {
			t.Errorf("%s: the cause is lost: %v", name, err)
		}
	}
}
