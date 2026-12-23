package graph

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestDiscoverConditions(t *testing.T) {
	params := map[string]interface{}{"country": "US"}
	if got := discoverConditions(models.DiscoverFilter{}, params); len(got) != 0 || len(params) != 1 {
		t.Fatalf("empty filter gave %v and params %v", got, params)
	}

	injection := `Drama") OR 1=1 //`
	got := discoverConditions(models.DiscoverFilter{Genre: injection, Provider: "Netflix"}, params)
	if len(got) != 2 {
		t.Fatalf("want 2 conditions, got %v", got)
	}
	if strings.Contains(strings.Join(got, " "), "Drama") {
		t.Fatal("filter value is part of the query text")
	}
	if params["genre"] != injection || params["provider"] != "Netflix" {
		t.Fatalf("params = %v", params)
	}
	if _, ok := params["theme"]; ok {
		t.Fatal("unset filter added a parameter")
	}
}

func TestDropNominationsOfWinners(t *testing.T) {
	film := func(id int64, nomination bool) models.AwardWinner {
		return models.AwardWinner{Movie: models.Movie{TMDBID: id}, IsNomination: nomination}
	}
	got := dropNominationsOfWinners([]models.AwardWinner{film(1, true), film(1, false), film(2, true)})
	want := []models.AwardWinner{film(1, false), film(2, true)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestOptionalScores(t *testing.T) {
	if optionalFloat(nil) != nil {
		t.Fatal("nil score must become a null parameter")
	}
	zero := 0.0
	if optionalFloat(&zero) != 0.0 {
		t.Fatal("a score of 0 must be stored")
	}
	if floatPtr(nil) != nil {
		t.Fatal("missing property must stay unknown")
	}
	if p := floatPtr(0.0); p == nil || *p != 0 {
		t.Fatal("a stored 0 must not read as unknown")
	}
}
