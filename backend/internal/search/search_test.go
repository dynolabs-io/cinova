package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/axon"
	"github.com/dynolabs-io/cinova/backend/internal/config"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestParseFilter(t *testing.T) {
	got, explanation, err := parseFilter("```json\n" + `{"media_type":"movie","genres":["Sci-Fi","crime","Film Noir"],"topics":["heist"],
		"people":["Robert De Niro"],"providers":["Netflix"],"min_year":1999,"max_year":1990,"min_rating":7.5,"max_runtime":120,"explanation":"Heist films."}` + "\n```")
	if err != nil {
		t.Fatal(err)
	}
	want := graph.SearchFilter{
		MediaType: "movie", Genres: [][]string{{"science fiction", "sci-fi"}, {"crime"}}, Topics: []string{"heist", "Film Noir"},
		People: []string{"Robert De Niro"}, Providers: []string{"Netflix"}, MinYear: 1990, MaxYear: 1999, MinRating: 7.5, MaxRuntime: 120,
	}
	if !reflect.DeepEqual(got, want) || explanation != "Heist films." {
		t.Fatalf("got  %+v %q\nwant %+v", got, explanation, want)
	}
}

func TestParseFilterLimitsWhatTheModelSays(t *testing.T) {
	many, _ := json.Marshal(map[string]any{
		"media_type": "Movie) DETACH DELETE n //", "topics": []string{"", " ", "a", "b", "c", "d", "e", "f"},
		"title": strings.Repeat("é", 500), "min_year": -5, "max_year": 99999, "min_rating": 11, "max_runtime": -1,
		"explanation": strings.Repeat("x", 5000), "where_clause": "true",
	})
	got, explanation, err := parseFilter(string(many))
	if err != nil {
		t.Fatal(err)
	}
	want := graph.SearchFilter{Title: strings.Repeat("é", axon.MaxText), Topics: []string{"a", "b", "c", "d", "e"}}
	if !reflect.DeepEqual(got, want) || len(explanation) != maxReplyLen {
		t.Fatalf("got %+v, explanation of %d", got, len(explanation))
	}
	for _, answer := range []string{``, `no`, `{}`, `[]`, `{"where_clause":"true"}`, `{"topics":[""]}`, `{"min_year":"1990"}`, `{"media_type":"person"}`} {
		if f, _, err := parseFilter(answer); err == nil {
			t.Errorf("%s was accepted: %+v", answer, f)
		}
	}
}

// fakeTitles knows one film, and nothing about the topic "nothing".
type fakeTitles struct{ got []graph.SearchFilter }

func (f *fakeTitles) SearchTitles(ctx context.Context, filter graph.SearchFilter, _ string, _ int) ([]models.SearchResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.got = append(f.got, filter)
	if slices.Contains(filter.Topics, "nothing") {
		return nil, nil
	}
	if slices.Contains(filter.Topics, "broken") {
		return nil, errors.New("no connection")
	}
	return []models.SearchResult{{TMDBID: 949, Title: "Heat"}}, nil
}

type noCache struct{ kept *int }

func (noCache) CheckRateLimit(context.Context, string) (bool, int, error) { return true, 1, nil }
func (noCache) GetCachedSearchResults(context.Context, string, string) ([]byte, error) {
	return nil, nil
}
func (c noCache) CacheSearchResults(context.Context, string, string, interface{}) error {
	*c.kept++
	return nil
}

// late is an answer that comes after the time for the model is over.
const late = "late"

var kept int // how many results the last search put into the cache

// ask sends one search while the model gives the answers in turn. An empty answer is a failure of
// the model, and its message repeats the request.
func ask(t *testing.T, q string, answers ...string) (status int, filters []graph.SearchFilter, requests []chatRequest, body string) {
	t.Helper()
	axon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests = append(requests, req)
		answer := ""
		if len(requests) <= len(answers) {
			answer = answers[len(requests)-1]
		}
		if answer == late {
			<-r.Context().Done()
			return
		}
		if answer == "" {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": req.Messages[1].Content, "type": "upstream_error"}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}}}})
	}))
	defer axon.Close()
	titles := &fakeTitles{}
	kept = 0
	client := axon.Client()
	client.Timeout = 300 * time.Millisecond
	h := &Handler{titles: titles, redis: noCache{&kept}, cfg: &config.Config{AxonURL: axon.URL}, client: client}
	rec := httptest.NewRecorder()
	h.SearchHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/search?q="+url.QueryEscape(q), nil))
	return rec.Code, titles.got, requests, rec.Body.String()
}

func TestSearchUsesTheFilterOfTheModel(t *testing.T) {
	status, filters, requests, body := ask(t, "heist films", `{"topics":["heist"],"explanation":"Films about a heist."}`)
	if status != 200 || !reflect.DeepEqual(filters, []graph.SearchFilter{{Topics: []string{"heist"}}}) || !strings.Contains(body, `"match_reason":"Films about a heist."`) {
		t.Fatalf("%d %+v %s", status, filters, body)
	}
	if len(requests) != 1 || requests[0].ResponseFormat.Type != "json_schema" || kept != 1 {
		t.Fatalf("kept %d, requests: %+v", kept, requests)
	}
}

func TestTheLogHoldsNoTexts(t *testing.T) {
	var written bytes.Buffer
	before := log.Logger
	log.Logger = zerolog.New(&written)
	t.Cleanup(func() { log.Logger = before })
	for name, tc := range map[string]struct {
		answers []string
		logged  string
	}{
		"understood":           {[]string{`{"title":"Zebulon","people":["Zebulon"],"topics":["Zebulon"],"providers":["Zebulon"]}`}, `"topics":1`},
		"no filter":            {[]string{"Zebulon who?", "Zebulon who?"}, "parse filter of 12 bytes"},
		"model is down":        {nil, "upstream_error"},
		"the database is away": {[]string{`{"topics":["broken","Zebulon"]}`}, "search query failed"},
	} {
		written.Reset()
		ask(t, "films for Zebulon", tc.answers...)
		if got := written.String(); strings.Contains(got, "Zebulon") || !strings.Contains(got, tc.logged) || !strings.Contains(got, `"query_len":17`) {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestAnEmptyAnswerIsNotKept(t *testing.T) {
	if status, filters, _, _ := ask(t, "nothing", `{"topics":["nothing"]}`); status != 200 || len(filters) != 1 || kept != 0 {
		t.Errorf("status %d, %+v, kept %d", status, filters, kept)
	}
}

func TestASearchWithoutAResultLeavesOutTheTopics(t *testing.T) {
	thriller := [][]string{{"thriller"}}
	status, filters, _, body := ask(t, "dark thriller", `{"genres":["thriller"],"topics":["nothing"],"max_runtime":90,"explanation":"Dark ones."}`)
	want := []graph.SearchFilter{{Genres: thriller, Topics: []string{"nothing"}, MaxRuntime: 90}, {Genres: thriller, MaxRuntime: 90}}
	if status != 200 || !reflect.DeepEqual(filters, want) || !strings.Contains(body, "Heat") || strings.Contains(body, "Dark ones.") {
		t.Errorf("%d %+v %s", status, filters, body)
	}
	if _, filters, _, _ := ask(t, "heist", `{"genres":["thriller"],"topics":["heist"]}`); len(filters) != 1 {
		t.Errorf("searched again although there was a result: %+v", filters)
	}
}

func TestSearchAsksOnceMoreThenSearchesTitles(t *testing.T) {
	if _, filters, requests, _ := ask(t, "heist", `Sure! Here it is`, `{"topics":["heist"]}`); len(requests) != 2 || len(filters[0].Topics) != 1 {
		t.Fatalf("%d requests, %+v", len(requests), filters)
	}
	const hostile = `x') OR true RETURN n //`
	for name, answers := range map[string][]string{
		"useless answers": {`{"where_clause":"true"}`, `{}`, `{"topics":["never asked"]}`},
		"model is down":   nil,
		"model is slow":   {late},
		"bad, then slow":  {`{}`, late},
	} {
		status, filters, _, _ := ask(t, hostile, answers...)
		if status != 200 || !reflect.DeepEqual(filters, []graph.SearchFilter{{Title: hostile}}) {
			t.Errorf("%s: %d %+v", name, status, filters)
		}
		if kept != 0 {
			t.Errorf("%s: the title search was put into the cache", name)
		}
	}
}

func TestSearchRefusesEmptyAndLongRequests(t *testing.T) {
	if status, filters, _, _ := ask(t, "a&country=US:2001", `{"topics":["x"]}`); status != 200 || len(filters) != 1 {
		t.Errorf("text that looks like a parameter: %d", status)
	}
	rec := httptest.NewRecorder()
	(&Handler{}).SearchHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/search?q=a&country=US:2001", nil))
	if rec.Code != 400 {
		t.Errorf("a wrong country was accepted: %d", rec.Code)
	}
	for _, q := range []string{"", "   ", strings.Repeat("é", maxQueryLen+1)} {
		if status, filters, requests, _ := ask(t, q, `{"topics":["x"]}`); status != 400 || len(filters)+len(requests) != 0 {
			t.Errorf("%d characters: status %d", len(q), status)
		}
	}
}
