package chat

import (
	"strings"

	"github.com/dynolabs-io/cinova/backend/internal/axon"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
)

// filmGenres has the names that TMDB gives the genres of films.
var filmGenres = func() map[string]string {
	m := map[string]string{"sci-fi": "Science Fiction", "tv movie": "TV Movie"}
	for _, g := range strings.Split(axon.Genres, ", ") {
		m[strings.ToLower(g)] = g
	}
	return m
}()

// Filters checks what a model read from the conversation, before the database is asked for it.
// What could not match a film as the person means it is left out, so that the rest still counts.
// lowestScore holds when the model names no score.
func Filters(f graph.ChatFilters, lowestScore float64) graph.ChatFilters {
	var genres, others []string
	for _, g := range axon.Texts(f.Genres) {
		if name := filmGenres[strings.ToLower(g)]; name != "" {
			genres = append(genres, name)
		} else {
			others = append(others, g)
		}
	}
	f.Genres, f.Themes = genres, axon.Texts(f.Themes)
	if len(genres) == 0 { // "Noir" is a theme. Beside a genre it would only take films away
		f.Themes = append(f.Themes, others...)
	}
	f.Moods, f.Providers = axon.Texts(f.Moods), axon.Texts(f.Providers)
	f.Directors, f.Actors = axon.Texts(f.Directors), axon.Texts(f.Actors)
	f.Language = axon.Text(f.Language, axon.MaxText)
	f.MinYear, f.MaxYear = axon.Years(f.MinYear, f.MaxYear)

	switch {
	case len(f.Directors) > 0 || len(f.Actors) > 0 || f.Language != "":
		f.MinScore = 0 // every film of that person or in that language
	case f.MinScore <= 0:
		f.MinScore = lowestScore
	}
	return f
}
