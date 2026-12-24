package handlers

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/config"
)

type answers func(*http.Request) (*http.Response, error)

func (f answers) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The error goes to the log. The message of the speech service can repeat what somebody said.
func TestAFailedTranscriptionSaysTheKindAndNotTheText(t *testing.T) {
	h := NewSTTHandler(&config.Config{GroqAPIKey: "key"})
	h.client.Transport = answers(func(*http.Request) (*http.Response, error) {
		body := `{"error":{"message":"Zebulon","type":"invalid_request_error","code":"bad_audio"}}`
		return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	_, err := h.callGroqWhisper([]byte("sound"), "voice.m4a")
	if want := `groq returned 400, type "invalid_request_error", code bad_audio`; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}
