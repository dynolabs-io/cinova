package wikidata

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"
)

// fightClub is a short form of a real answer.
const fightClub = `{"entities":{"Q190050":{"id":"Q190050",
	"labels":{"mul":{"language":"mul","value":"Fight Club"}},
	"sitelinks":{"enwiki":{"site":"enwiki","title":"Fight Club"}},
	"claims":{
		"P31":[{"mainsnak":{"snaktype":"value","datavalue":{"value":{"id":"Q11424"}}},"rank":"normal"}],
		"P57":[{"mainsnak":{"datavalue":{"value":{"id":"Q2"}}},"rank":"normal"},{"mainsnak":{"datavalue":{"value":{"id":"Q3"}}},"rank":"deprecated"},
			{"mainsnak":{"datavalue":{"value":{"id":"Q1"}}},"rank":"preferred"},{"mainsnak":{"snaktype":"somevalue"},"rank":"normal"},{"mainsnak":{"datavalue":{"value":{"id":"Q2"}}},"rank":"normal"}],
		"P577":[{"mainsnak":{"datavalue":{"value":{"time":"+1999-09-10T00:00:00Z","precision":11}}},"rank":"normal"}],
		"P1476":[{"mainsnak":{"datavalue":{"value":{"text":"Fight Club","language":"en"}}},"rank":"normal"}],
		"P2047":[{"mainsnak":{"datavalue":{"value":{"amount":"+139","unit":"http://www.wikidata.org/entity/Q7727"}}},"rank":"normal"}],
		"P4947":[{"mainsnak":{"datavalue":{"value":"550"}},"rank":"normal"}],
		"P444":[
			{"mainsnak":{"datavalue":{"value":"7.4/10"}},"rank":"normal","qualifiers":{"P447":[{"datavalue":{"value":{"id":"Q105584"}}}]}},
			{"mainsnak":{"datavalue":{"value":"81%"}},"rank":"normal","qualifiers":{"P447":[{"datavalue":{"value":{"id":"Q105584"}}}],"P585":[{"datavalue":{"value":{"time":"+2026-01-15T00:00:00Z","precision":11}}}]}},
			{"mainsnak":{"datavalue":{"value":"79%"}},"rank":"normal","qualifiers":{"P447":[{"datavalue":{"value":{"id":"Q105584"}}}],"P585":[{"datavalue":{"value":{"time":"+2021-10-05T00:00:00Z","precision":11}}}]}},
			{"mainsnak":{"datavalue":{"value":"67/100"}},"rank":"normal","qualifiers":{"P447":[{"datavalue":{"value":{"id":"Q150248"}}}]}},
			{"mainsnak":{"datavalue":{"value":"99/100"}},"rank":"normal","qualifiers":[]}]}},
	"Q9":{"id":"Q9","missing":""},"Q8":{"id":"Q8","labels":[],"claims":[],"sitelinks":[]}}}`

func answering(body string) *Client {
	client := NewClient()
	client.httpClient.Transport = answers(func(*http.Request) (string, error) { return body, nil })
	return client
}

func TestGetItems(t *testing.T) {
	items, err := answering(fightClub).GetItems(context.Background(), []string{"Q190050", "Q9", "Q8"}, true)
	if err != nil {
		t.Fatal(err)
	}
	film := items["Q190050"]
	for what, c := range map[string][2]any{
		"name":             {film.Name(), "Fight Club"},
		"article":          {film.Sitelinks["enwiki"].Title, "Fight Club"},
		"directors":        {film.Items("P57"), []string{"Q1", "Q2"}},
		"number":           {film.Text("P4947"), "550"},
		"no such property": {film.Text("P18"), ""},
		"text of an item":  {film.Text("P31"), ""},
		"day":              {film.All("P577")[0].Date(), "1999-09-10"},
		"missing":          {items["Q9"].Name(), ""},
		"empty":            {len(items["Q8"].All("P57")), 0},
	} {
		if !reflect.DeepEqual(c[0], c[1]) {
			t.Errorf("%s: %v, want %v", what, c[0], c[1])
		}
	}
	if length, unit := film.All("P2047")[0].Amount(); length != 139 || unit != "Q7727" {
		t.Errorf("runtime %v %s", length, unit)
	}
	if title, language := film.All("P1476")[0].Title(); title != "Fight Club" || language != "en" {
		t.Errorf("title %q in %q", title, language)
	}
	if critics := film.Critics(); critics.RTScore != 0.81 || critics.MetaScore != 0.67 || critics.IMDbScore != -1 {
		t.Errorf("critics %+v", critics)
	}
}

func TestDates(t *testing.T) {
	for value, want := range map[string]string{
		`{"time":"+1999-10-15T00:00:00Z","precision":11}`: "1999-10-15",
		`{"time":"+1999-10-00T00:00:00Z","precision":10}`: "1999-10",
		`{"time":"+1999-00-00T00:00:00Z","precision":9}`:  "1999",
		`{"time":"+1990-00-00T00:00:00Z","precision":8}`:  "", // the nineties
		`{"time":"-0300-00-00T00:00:00Z","precision":9}`:  "",
		`"1999"`: "",
	} {
		var v Value
		v.Data.Value = json.RawMessage(value)
		if got := v.Date(); got != want {
			t.Errorf("%s: %q, want %q", value, got, want)
		}
	}
}

func TestFindItems(t *testing.T) {
	client := NewClient()
	client.httpClient.Transport = answers(func(r *http.Request) (string, error) {
		if q := r.URL.Query().Get("srsearch"); q != "haswbstatement:P4947=550|P4947=949" {
			t.Errorf("asked for %q", q)
		}
		return `{"query":{"search":[{"title":"Q190050"},{"title":"Q42198"}]}}`, nil
	})
	if ids, err := client.FindItems(context.Background(), "P4947", []int{550, 949}); err != nil || !reflect.DeepEqual(ids, []string{"Q190050", "Q42198"}) {
		t.Errorf("%v, %v", ids, err)
	}

	var busy *BusyError
	_, err := answering(`{"error":{"code":"cirrussearch-too-busy-error","info":"Search is currently too busy."}}`).FindItems(context.Background(), "P4947", []int{550})
	if !errors.As(err, &busy) || busy.Host != "www.wikidata.org" {
		t.Errorf("a busy search: %v", err)
	}
	if _, err := answering(`{"error":{"code":"internal_api_error","info":"Oh"}}`).FindItems(context.Background(), "P4947", []int{550}); err == nil || errors.As(err, &busy) && busy == nil {
		t.Errorf("a broken search: %v", err)
	}
}

func TestGetIntroductions(t *testing.T) {
	texts, err := answering(`{"query":{"normalized":[{"from":"the_Matrix 1","to":"The Matrix 1"}],"redirects":[{"from":"The Matrix 1","to":"The Matrix"}],
		"pages":{"1":{"title":"The Matrix","extract":"The Matrix is a film.\n"},"2":{"title":"Heat","extract":"Heat is a film."},"-1":{"title":"Nothing","missing":""}}}}`).
		GetIntroductions(context.Background(), []string{"the_Matrix 1", "Heat", "Nothing"})
	if want := map[string]string{"the_Matrix 1": "The Matrix is a film.", "Heat": "Heat is a film."}; err != nil || !reflect.DeepEqual(texts, want) {
		t.Errorf("%v, %v", texts, err)
	}
	if texts, err := answering("503").GetIntroductions(context.Background(), nil); err != nil || len(texts) != 0 {
		t.Errorf("asked for nothing: %v, %v", texts, err)
	}
}
