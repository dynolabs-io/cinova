package search

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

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
	want := graph.SearchFilter{Title: strings.Repeat("é", maxTextLen), Topics: []string{"a", "b", "c", "d", "e"}}
	if !reflect.DeepEqual(got, want) || len(explanation) != maxReplyLen {
		t.Fatalf("got %+v, explanation of %d", got, len(explanation))
	}
	for _, answer := range []string{``, `no`, `{}`, `[]`, `{"where_clause":"true"}`, `{"topics":[""]}`, `{"min_year":"1990"}`, `{"media_type":"person"}`} {
		if f, _, err := parseFilter(answer); err == nil {
			t.Errorf("%s was accepted: %+v", answer, f)
		}
	}
}

type fakeTitles struct{ got []graph.SearchFilter }

func (f *fakeTitles) SearchTitles(_ context.Context, filter graph.SearchFilter, _ string, _ int) ([]models.SearchResult, error) {
	f.got = append(f.got, filter)
	return []models.SearchResult{{TMDBID: 949, Title: "Heat"}}, nil
}

type noCache struct{}

func (noCache) CheckRateLimit(context.Context, string) (bool, int, error) { return true, 1, nil }
func (noCache) GetCachedSearchResults(context.Context, string, string) ([]byte, error) {
	return nil, nil
}
func (noCache) CacheSearchResults(context.Context, string, string, interface{}) error { return nil }

// ask sends one search while the model gives the answers in turn. An empty answer is a failure of the model.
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
		if answer == "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}}}})
	}))
	defer axon.Close()
	titles := &fakeTitles{}
	h := &Handler{titles: titles, redis: noCache{}, cfg: &config.Config{AxonURL: axon.URL}, client: axon.Client()}
	rec := httptest.NewRecorder()
	h.SearchHandler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/search?q="+url.QueryEscape(q), nil))
	return rec.Code, titles.got, requests, rec.Body.String()
}

func TestSearchUsesTheFilterOfTheModel(t *testing.T) {
	status, filters, requests, body := ask(t, "heist films", `{"topics":["heist"],"explanation":"Films about a heist."}`)
	if status != 200 || !reflect.DeepEqual(filters, []graph.SearchFilter{{Topics: []string{"heist"}}}) || !strings.Contains(body, `"match_reason":"Films about a heist."`) {
		t.Fatalf("%d %+v %s", status, filters, body)
	}
	if len(requests) != 1 || requests[0].ResponseFormat.Type != "json_object" {
		t.Fatalf("requests: %+v", requests)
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
	} {
		status, filters, _, _ := ask(t, hostile, answers...)
		if status != 200 || !reflect.DeepEqual(filters, []graph.SearchFilter{{Title: hostile}}) {
			t.Errorf("%s: %d %+v", name, status, filters)
		}
	}
}

func TestSearchRefusesEmptyAndLongRequests(t *testing.T) {
	for _, q := range []string{"", "   ", strings.Repeat("é", maxQueryLen+1)} {
		if status, filters, requests, _ := ask(t, q, `{"topics":["x"]}`); status != 400 || len(filters)+len(requests) != 0 {
			t.Errorf("%d characters: status %d", len(q), status)
		}
	}
}
