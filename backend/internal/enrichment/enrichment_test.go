package enrichment

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

type fakeGraph struct{ texts map[int64]string }

func (f *fakeGraph) UpsertTheme(context.Context, int, string, float64, string) error { return nil }
func (f *fakeGraph) UpsertMood(context.Context, int, string, float64, string) error  { return nil }
func (f *fakeGraph) UpdateMovieEnrichmentText(_ context.Context, id int64, synopsis, _ string) error {
	f.texts[id] = synopsis
	return nil
}
func (f *fakeGraph) UpdateTVShowEnrichmentText(context.Context, int64, string, string) error {
	panic("these are movies")
}

func TestCountsWhatGotASynopsis(t *testing.T) {
	calls := 0
	axon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		content := "Sorry, no JSON today"
		if calls == 1 {
			// 1 twice, 2 without a synopsis, 99 was never asked for
			content = `{"results": [{"tmdb_id": 1, "cinova_synopsis": "One"}, {"tmdb_id": 1, "cinova_synopsis": "Again"},
				{"tmdb_id": 2, "cinova_editorial": "Two"}, {"tmdb_id": 99, "cinova_synopsis": "Other"}]}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}}}})
	}))
	defer axon.Close()

	movies := []models.Movie{}
	for id := int64(1); id <= BatchSize; id++ {
		movies = append(movies, models.Movie{TMDBID: id, Overview: "Text"})
	}
	graph := &fakeGraph{texts: map[int64]string{}}
	client := NewClient(axon.URL, "", "m", http.DefaultTransport)
	stored, err := client.enrichBatch(context.Background(), movies, graph, "movie")
	if stored != 1 || err != nil || calls != 1 {
		t.Errorf("stored %d after %d calls, %v", stored, calls, err)
	}
	if stored, err = client.enrichBatch(context.Background(), movies, graph, "movie"); stored != 0 || err == nil {
		t.Errorf("an answer without JSON: stored %d, %v", stored, err)
	}
	if want := map[int64]string{1: "One", 2: ""}; !reflect.DeepEqual(graph.texts, want) {
		t.Errorf("texts %v, want %v", graph.texts, want)
	}
}

// showGraph takes themes and moods as the graph does: "tv" is a show, everything else a film.
type showGraph struct {
	fakeGraph
	labels []string
}

func (g *showGraph) UpsertTheme(_ context.Context, _ int, name string, _ float64, mediaType string) error {
	g.labels = append(g.labels, mediaType+" "+name)
	return nil
}

func (g *showGraph) UpsertMood(ctx context.Context, id int, name string, score float64, mediaType string) error {
	return g.UpsertTheme(ctx, id, name, score, mediaType)
}

func (g *showGraph) UpdateTVShowEnrichmentText(ctx context.Context, id int64, synopsis, editorial string) error {
	return g.UpdateMovieEnrichmentText(ctx, id, synopsis, editorial)
}

func TestLabelsOfAShowStayWithTheShow(t *testing.T) {
	axon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		content := `{"results": [{"tmdb_id": 7, "themes": [{"name": "Heist", "score": 1}], "moods": [{"name": "tense", "score": 1}], "cinova_synopsis": "Text"}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}}}})
	}))
	defer axon.Close()
	graph := &showGraph{fakeGraph: fakeGraph{texts: map[int64]string{}}}
	stored, err := NewClient(axon.URL, "", "m", http.DefaultTransport).ProcessTVBatch(context.Background(), []models.TVShow{{TMDBID: 7, Overview: "Text"}}, graph)
	if want := []string{"tv Heist", "tv tense"}; stored != 1 || err != nil || !reflect.DeepEqual(graph.labels, want) {
		t.Errorf("stored %d, labels %q, %v", stored, graph.labels, err)
	}
}
