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
	for id := int64(1); id <= batchSize+1; id++ {
		movies = append(movies, models.Movie{TMDBID: id, Overview: "Text"})
	}
	graph := &fakeGraph{texts: map[int64]string{}}
	stored, err := NewClient(axon.URL, "", "m", http.DefaultTransport).enrichAll(context.Background(), movies, graph, "movie")
	if stored != 1 || err == nil || calls != 2 {
		t.Errorf("stored %d after %d calls, error %v: want 1, 2 and the error of the second batch", stored, calls, err)
	}
	if want := map[int64]string{1: "One", 2: ""}; !reflect.DeepEqual(graph.texts, want) {
		t.Errorf("texts %v, want %v", graph.texts, want)
	}
}
