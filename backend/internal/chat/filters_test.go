package chat

import (
	"context"
	"reflect"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestFilters(t *testing.T) {
	type f = graph.ChatFilters
	for name, tc := range map[string]struct{ said, want f }{
		"nothing":                   {f{}, f{MinScore: 55}},
		"genre in small letters":    {f{Genres: []string{"crime", " SCI-FI"}}, f{Genres: []string{"Crime", "Science Fiction"}, MinScore: 55}},
		"genre in its own letters":  {f{Genres: []string{"Science Fiction"}}, f{Genres: []string{"Science Fiction"}, MinScore: 55}},
		"genre the model has not":   {f{Genres: []string{"TV movie"}}, f{Genres: []string{"TV Movie"}, MinScore: 55}},
		"no genre, but a theme":     {f{Genres: []string{"Noir"}, Themes: []string{"Revenge"}}, f{Themes: []string{"Revenge", "Noir"}, MinScore: 55}},
		"a theme beside a genre":    {f{Genres: []string{"Noir", "crime"}}, f{Genres: []string{"Crime"}, MinScore: 55}},
		"empty texts":               {f{Genres: []string{""}, Themes: []string{"", " "}, Moods: []string{""}, Providers: []string{""}}, f{MinScore: 55}},
		"nobody":                    {f{Directors: []string{""}, Actors: []string{" "}, Language: " ", MinScore: 70}, f{MinScore: 70}},
		"empty beside a mood":       {f{Moods: []string{"", "Tense"}}, f{Moods: []string{"Tense"}, MinScore: 55}},
		"year of two digits":        {f{MinYear: 90, MaxYear: 95}, f{MinYear: 1990, MaxYear: 1995, MinScore: 55}},
		"years in the wrong order":  {f{MinYear: 1999, MaxYear: 1990}, f{MinYear: 1990, MaxYear: 1999, MinScore: 55}},
		"no year":                   {f{MinYear: 5, MaxYear: 99999}, f{MinScore: 55}},
		"no lowest score, director": {f{Directors: []string{"Michael Mann"}, MinScore: 70}, f{Directors: []string{"Michael Mann"}}},
		"no lowest score, actor":    {f{Actors: []string{"Al Pacino"}}, f{Actors: []string{"Al Pacino"}}},
		"no lowest score, language": {f{Language: "tr"}, f{Language: "tr"}},
		"everything else stays":     {f{Providers: []string{"Netflix"}, MaxRuntime: 90, MinScore: 70}, f{Providers: []string{"Netflix"}, MaxRuntime: 90, MinScore: 70}},
	} {
		if got := Filters(tc.said, 55); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, tc.want)
		}
	}
}

// What the model says goes through Filters on both ways to the database.
func TestTheDatabaseGetsCheckedFilters(t *testing.T) {
	intent := says(`{"needs_clarification":false,"genres":["crime"],"themes":[""],"max_year":95}`)
	want := graph.ChatFilters{Genres: []string{"Crime"}, MaxYear: 1995, MinScore: defaultMinScore}
	films := []models.MovieSummary{{TMDBID: 1, Title: "Heat"}, {TMDBID: 2, Title: "Ronin"}, {TMDBID: 3, Title: "Casino"}}

	repo := &fakeTitles{films: films}
	s := model(t, intent, says(`{"reply":"Three thieves.","recommendations":[{"tmdb_id":2,"title":"Ronin","reason":"Tense"}]}`))
	s.repo = repo
	answer, err := s.Chat(context.Background(), "", "phone", "conv", "US", nil, "crime films until 95")
	if err != nil || answer.Reply != "Three thieves." || len(answer.Suggestions) != 1 || !reflect.DeepEqual(repo.filters, []graph.ChatFilters{want}) {
		t.Errorf("chat: %+v, %v, asked for %+v", answer, err, repo.filters)
	}

	repo = &fakeTitles{films: films}
	s = model(t, intent, streamed("Three thieves.|||[]")+ended("stop"))
	s.repo = repo
	if text, _ := stream(t, s, "crime films until 95"); text != "Three thieves." || !reflect.DeepEqual(repo.filters, []graph.ChatFilters{want}) {
		t.Errorf("stream: %q, asked for %+v", text, repo.filters)
	}
}
