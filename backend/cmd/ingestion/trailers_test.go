package main

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/youtube"
)

type trailers struct {
	open   []string
	stored map[string]string
}

func (s *trailers) GetMoviesWithoutVerticalTrailer(_ context.Context, limit int) ([]models.Movie, error) {
	var out []models.Movie
	for id, title := range s.open {
		if s.stored[title] == "" && len(out) < limit {
			out = append(out, models.Movie{TMDBID: int64(id), Title: title})
		}
	}
	return out, nil
}

func (s *trailers) SetVerticalTrailerKey(_ context.Context, id int, key string) error {
	s.stored[s.open[id]] = key
	return nil
}

func TestAFailedSearchLeavesTheFilmOpen(t *testing.T) {
	broken := errors.New("API key not valid")
	for name, c := range map[string]struct {
		open   []string
		stored map[string]string
		fails  bool
	}{
		"all looked for": {[]string{"found", "none"}, map[string]string{"found": "abc", "none": "NOT_FOUND"}, false},
		"used up":        {[]string{"found", "used up", "none"}, map[string]string{"found": "abc"}, false},
		"one breaks":     {[]string{"broken", "found", "none"}, map[string]string{"found": "abc", "none": "NOT_FOUND"}, true},
		"wrong key":      {[]string{"broken", "broken", "broken", "found"}, map[string]string{}, true},
	} {
		s := &trailers{open: c.open, stored: map[string]string{}}
		err := runVerticalTrailerIngestion(context.Background(), s, func(title string, _ int) (string, error) {
			switch title {
			case "found":
				return "abc", nil
			case "used up":
				return "", youtube.ErrQuotaExceeded
			case "broken":
				return "", broken
			}
			return "", nil
		}, 50)
		if (err != nil) != c.fails || !maps.Equal(s.stored, c.stored) {
			t.Errorf("%s: stored %v, error %v", name, s.stored, err)
		}
	}
}
