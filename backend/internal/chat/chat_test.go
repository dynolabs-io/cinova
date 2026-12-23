package chat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/config"
	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestDisplayReply(t *testing.T) {
	for stored, want := range map[string]string{
		"Try Heat." + recommendedPrefix + "Heat, Ronin]": "Try Heat.",
		"What mood are you in?":                          "What mood are you in?",
		"Quoting [Recommended: x] inline":                "Quoting [Recommended: x] inline",
	} {
		if got := DisplayReply(stored); got != want {
			t.Errorf("DisplayReply(%q) = %q, want %q", stored, got, want)
		}
	}
}

func model(t *testing.T, answer string) *Service {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, answer) }))
	t.Cleanup(srv.Close)
	return &Service{cfg: &config.Config{AxonURL: srv.URL}, client: srv.Client()}
}

func TestOnlyAWholeStreamIsAnAnswer(t *testing.T) {
	text := func(s string) string {
		b, _ := json.Marshal(s)
		return `data: {"choices":[{"delta":{"content":` + string(b) + `},"finish_reason":null}]}` + "\n\n"
	}
	end := func(reason string) string {
		return `data: {"choices":[{"delta":{},"finish_reason":"` + reason + `"}]}` + "\n\ndata: [DONE]\n\n"
	}
	recs := `[{"tmdb_id":949,"title":"Heat","reason":"Tense"}]`
	for name, c := range map[string]struct{ stream, reply, recs, failure string }{
		"whole":           {text("Two thieves.||") + text("|"+recs) + end("stop"), "Two thieves.", recs, ""},
		"too long":        {text("Two thieves.|||") + text(recs[:20]) + end("length"), "Two thieves.", "", ""},
		"breaks off":      {text("Two thieves and"), "Two thieves a", "", "no end"},
		"error in stream": {text("Two thieves.") + `data: {"error":{"message":"overloaded"}}` + "\n\n", "Two thieve", "", "overloaded"},
		"error in films":  {text("Two thieves.|||[") + `data: {"error":{"message":"overloaded"}}` + "\n\n", "Two thieves.", "", ""},
		"refused":         {end("content_filter"), "", "", "content_filter"},
		"empty":           {end("stop"), "", "", "stop"},
	} {
		w := httptest.NewRecorder()
		reply, got, err := model(t, c.stream).streamAxonToSSE(context.Background(), nil, 100, w, w)
		if reply != c.reply || got != c.recs {
			t.Errorf("%s: %q, %q", name, reply, got)
		}
		sent := ""
		for _, line := range strings.Split(w.Body.String(), "\n") {
			var event struct{ Text string }
			if data, ok := strings.CutPrefix(line, "data: "); ok && json.Unmarshal([]byte(data), &event) == nil {
				sent += event.Text
			}
		}
		if sent != c.reply {
			t.Errorf("%s: the client got %q", name, sent)
		}
		if (err != nil) != (c.failure != "") || err != nil && !strings.Contains(err.Error(), c.failure) {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

func TestSchemasAreJSON(t *testing.T) {
	s := model(t, `{"choices":[{"message":{"content":"{\"needs_clarification\":false,\"reply\":\"Hi\"}"}}]}`)
	if _, _, err := s.extractIntent(context.Background(), nil, "a heist film"); err != nil {
		t.Error(err)
	}
	if out, err := s.writeRecommendations(context.Background(), nil, "a heist film", nil, []models.MovieSummary{}, "US", nil, false); err != nil || out.Reply != "Hi" {
		t.Errorf("%v, %v", out, err)
	}
}
