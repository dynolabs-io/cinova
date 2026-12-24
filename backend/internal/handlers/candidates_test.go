package handlers

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
)

type askedFilters struct{ filters graph.ChatFilters }

func (a *askedFilters) FetchCandidates(_ context.Context, filters graph.ChatFilters, _ string) ([]models.MovieSummary, bool) {
	a.filters = filters
	return []models.MovieSummary{}, false
}

func TestCandidatesAreAskedWithCheckedFilters(t *testing.T) {
	films := &askedFilters{}
	rec := httptest.NewRecorder()
	(&CandidatesHandler{svc: films}).GetCandidates(rec, httptest.NewRequest("POST", "/", strings.NewReader(
		`{"intent":{"genres":["crime"],"themes":[""],"directors":[""],"max_year":95}}`)))
	want := graph.ChatFilters{Genres: []string{"Crime"}, MaxYear: 1995, MinScore: 40}
	if !reflect.DeepEqual(films.filters, want) || !strings.Contains(rec.Body.String(), `"candidates":[]`) {
		t.Errorf("asked for %+v, answer %s", films.filters, rec.Body)
	}
}
