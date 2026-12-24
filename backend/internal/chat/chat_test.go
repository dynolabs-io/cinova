package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/config"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/langfuse"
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

// model is the chat with a model that gives these answers in turn, and then an error with a
// message that repeats the request.
func model(t *testing.T, answers ...string) *Service {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(answers) == 0 {
			request, _ := io.ReadAll(r.Body)
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": string(request), "type": "upstream_error"}})
			return
		}
		_, _ = io.WriteString(w, answers[0])
		answers = answers[1:]
	}))
	t.Cleanup(srv.Close)
	return &Service{cfg: &config.Config{AxonURL: srv.URL}, client: srv.Client(), pg: &fakeMessages{}, tracer: langfuse.NewClient("", "", "")}
}

// says is an answer of the model that is not streamed.
func says(content string) string {
	b, _ := json.Marshal(content)
	return `{"choices":[{"message":{"content":` + string(b) + `}}]}`
}

// streamed is a piece of an answer that is streamed, and ended is its end.
func streamed(text string) string {
	b, _ := json.Marshal(text)
	return `data: {"choices":[{"delta":{"content":` + string(b) + `},"finish_reason":null}]}` + "\n\n"
}

func ended(reason string) string {
	return `data: {"choices":[{"delta":{},"finish_reason":"` + reason + `"}]}` + "\n\ndata: [DONE]\n\n"
}

type fakeMessages struct{ kept []string }

func (f *fakeMessages) SaveChatMessage(_ context.Context, _ models.ChatOwner, _, _, content string) (int64, error) {
	f.kept = append(f.kept, content)
	return int64(len(f.kept)), nil
}

// stream sends one message and returns what the app gets: the text, and the films as JSON.
func stream(t *testing.T, s *Service, message string) (text, films string) {
	t.Helper()
	w := httptest.NewRecorder()
	if err := s.StreamChat(context.Background(), "", "phone", "conv", "US", nil, message, w, w); err != nil {
		t.Fatal(err)
	}
	var event struct {
		Type, Text string
		Items      json.RawMessage
	}
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			event.Type, event.Text, event.Items = "", "", nil
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				t.Fatal(err)
			}
			switch event.Type {
			case "delta":
				text += event.Text
			case "suggestions":
				films = string(event.Items)
			}
		}
	}
	if event.Type != "done" {
		t.Errorf("the last event is %q", event.Type)
	}
	return text, films
}

// requests keeps what the model is asked.
type requests struct {
	http.RoundTripper
	bodies []string
}

func (r *requests) RoundTrip(req *http.Request) (*http.Response, error) {
	copied, _ := req.GetBody()
	body, _ := io.ReadAll(copied)
	r.bodies = append(r.bodies, string(body))
	return r.RoundTripper.RoundTrip(req)
}

func TestTheModelReadsWhereAFilmStreams(t *testing.T) {
	offer := func(name, kind string) models.Provider { return models.Provider{ProviderName: name, Type: kind} }
	films := []models.MovieSummary{
		{TMDBID: 1, Title: "Charade", Providers: []models.Provider{offer("Tubi", "ads"), offer("Kanopy", "free"), offer("Apple", "rent"), offer("Apple", "buy")}},
		{TMDBID: 2, Title: "Heat", Providers: []models.Provider{offer("Hulu", "ads"), offer("Hulu", "flatrate"), offer("Netflix", "flatrate"), offer("Netflix", "ads"), offer("Roku", "ads"), offer("Roku", "free")}},
		{TMDBID: 3, Title: "Ronin", Providers: []models.Provider{offer("Apple", "rent")}},
	}
	intent := says(`{"needs_clarification":false}`)
	for name, answer := range map[string]string{"chat": says(`{"reply":"Hi"}`), "stream": streamed("Hi|||[]") + ended("stop")} {
		s := model(t, intent, answer)
		asked := &requests{RoundTripper: s.client.Transport}
		s.repo, s.client.Transport = &fakeTitles{films: films}, asked
		if name == "stream" {
			stream(t, s, "something on Tubi")
		} else if _, err := s.Chat(context.Background(), "", "phone", "conv", "US", nil, "something on Tubi"); err != nil {
			t.Error(err)
		}
		if len(asked.bodies) != 2 {
			t.Fatalf("%s: %d requests", name, len(asked.bodies))
		}
		for _, part := range []string{"Streaming:Tubi (free with ads)/Kanopy (free) |", "Streaming:Hulu/Netflix/Roku (free) |", "Streaming: |"} {
			if !strings.Contains(asked.bodies[1], part) {
				t.Errorf("%s: the model does not read %q: %s", name, part, asked.bodies[1])
			}
		}
	}
}

// Without one film the answer says so, and the model, which would recommend some, is not asked.
func TestNoFilmIsFound(t *testing.T) {
	intent := says(`{"needs_clarification":false,"genres":["Crime"]}`)
	invented := `{"reply":"Watch these!","recommendations":[{"tmdb_id":949,"title":"Heat","reason":"Tense"}]}`
	for name, repo := range map[string]*fakeTitles{
		"no films":             {films: []models.MovieSummary{}},
		"the database is away": {err: errors.New("no connection")},
	} {
		messages := &fakeMessages{}
		s := model(t, intent, says(invented))
		s.repo, s.pg = repo, messages
		answer, err := s.Chat(context.Background(), "", "phone", "conv", "US", nil, "a crime film")
		if err != nil || answer.Reply != nothingFound || answer.Suggestions == nil || len(answer.Suggestions) != 0 {
			t.Errorf("%s: %+v, %v", name, answer, err)
		}

		s = model(t, intent, streamed("Watch these!|||[]")+ended("stop"))
		s.repo, s.pg = repo, messages
		if text, films := stream(t, s, "a crime film"); text != nothingFound || films != "[]" {
			t.Errorf("%s: streamed %q with the films %s", name, text, films)
		}
		if want := []string{"a crime film", nothingFound, "a crime film", nothingFound}; !slices.Equal(messages.kept, want) {
			t.Errorf("%s: kept %q", name, messages.kept)
		}
	}
}

func TestTheLogHoldsNoTexts(t *testing.T) {
	var written bytes.Buffer
	before := log.Logger
	log.Logger = zerolog.New(&written)
	t.Cleanup(func() { log.Logger = before })
	films := []models.MovieSummary{{TMDBID: 1, Title: "Heat"}, {TMDBID: 2, Title: "Ronin"}, {TMDBID: 3, Title: "Casino"}}
	understood, failed := says(`{"needs_clarification":false}`), `data: {"error":{"message":"Zebulon","type":"overloaded_error","code":529}}`+"\n\n"
	for name, tc := range map[string]struct {
		streams bool
		answers []string
		logged  []string
	}{
		"no JSON":                   {false, []string{says("Zebulon who?"), says("Zebulon who?")}, []string{"parse intent of 12 bytes", "parse recommendations of 12 bytes"}},
		"the model is down":         {false, nil, []string{"intent extraction failed", "recommendation generation failed", "upstream_error"}},
		"stream, no JSON":           {true, []string{says("Zebulon who?"), streamed("Watch these.|||[Zebulon]") + ended("stop")}, []string{"parse intent of 12 bytes", `"bytes":9`}},
		"stream, the model fails":   {true, []string{understood, streamed("Watch") + failed}, []string{"overloaded_error", "529"}},
		"stream, the model is down": {true, nil, []string{"intent extraction failed", "sending fallback", "upstream_error"}},
	} {
		written.Reset()
		s := model(t, tc.answers...)
		s.repo = &fakeTitles{films: films}
		if tc.streams {
			stream(t, s, "films for Zebulon")
		} else if _, err := s.Chat(context.Background(), "", "phone", "conv", "US", nil, "films for Zebulon"); err != nil {
			t.Error(err)
		}
		got := written.String()
		for _, part := range tc.logged {
			if !strings.Contains(got, part) {
				t.Errorf("%s: %q is not in the log: %s", name, part, got)
			}
		}
		if strings.Contains(got, "Zebulon") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestAQuestionBackWithoutFilms(t *testing.T) {
	s := model(t, says(`{"needs_clarification":true,"clarifying_question":"Something funny?"}`))
	s.repo = &fakeTitles{err: errors.New("the database is away")}
	if text, films := stream(t, s, "something"); text != "Something funny?" || films != "[]" { // null is no list
		t.Errorf("%q with the films %s", text, films)
	}
}

func TestOnlyAWholeStreamIsAnAnswer(t *testing.T) {
	text, end := streamed, ended
	recs := `[{"tmdb_id":949,"title":"Heat","reason":"Tense"}]`
	for name, c := range map[string]struct{ stream, reply, recs, failure string }{
		"whole":           {text("Two thieves.||") + text("|"+recs) + end("stop"), "Two thieves.", recs, ""},
		"too long":        {text("Two thieves.|||") + text(recs[:20]) + end("length"), "Two thieves.", "", ""},
		"breaks off":      {text("Two thieves and"), "Two thieves a", "", "no end"},
		"error in stream": {text("Two thieves.") + `data: {"error":{"message":"busy","type":"overloaded_error"}}` + "\n\n", "Two thieve", "", "overloaded"},
		"error in films":  {text("Two thieves.|||[") + `data: {"error":{"message":"busy","type":"overloaded_error"}}` + "\n\n", "Two thieves.", "", ""},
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
	answer := says(`{"needs_clarification":false,"reply":"Hi"}`)
	s := model(t, answer, answer)
	if _, _, err := s.extractIntent(context.Background(), nil, "a heist film"); err != nil {
		t.Error(err)
	}
	if out, err := s.writeRecommendations(context.Background(), nil, "a heist film", nil, []models.MovieSummary{{TMDBID: 949, Title: "Heat"}}, "US", nil, false); err != nil || out.Reply != "Hi" {
		t.Errorf("%v, %v", out, err)
	}
}

type fakeTitles struct {
	err     error
	asked   string
	limit   time.Duration
	films   []models.MovieSummary
	filters []graph.ChatFilters // of the films that were asked for
}

func (f *fakeTitles) GetChatCandidates(_ context.Context, filters graph.ChatFilters, _ string) ([]models.MovieSummary, error) {
	f.filters = append(f.filters, filters)
	return f.films, f.err
}

func (f *fakeTitles) GetUserChatContext(ctx context.Context, ownerID string) (*graph.UserChatContext, error) {
	f.asked = ownerID
	if deadline, ok := ctx.Deadline(); ok {
		f.limit = time.Until(deadline)
	}
	return &graph.UserChatContext{SavedTitles: []string{"Heat"}}, f.err
}

func TestTheChatDoesNotDependOnTheTasteOfThePerson(t *testing.T) {
	repo := &fakeTitles{}
	s := &Service{repo: repo}
	if got := s.userContext(context.Background(), "", "phone"); got == nil || got.SavedTitles[0] != "Heat" || repo.asked != "phone" {
		t.Errorf("session: %+v of %q", got, repo.asked)
	}
	if s.userContext(context.Background(), "ann", "phone"); repo.asked != "ann" {
		t.Errorf("account: asked for %q", repo.asked)
	}
	if repo.limit <= 0 || repo.limit > 5*time.Second {
		t.Errorf("the person waits up to %v for it", repo.limit)
	}
	repo.err = errors.New("the database is away")
	if got := s.userContext(context.Background(), "ann", ""); got != nil {
		t.Errorf("after an error: %+v", got)
	}
}
