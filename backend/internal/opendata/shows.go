package opendata

import (
	"context"
	"regexp"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// Show is a series with what is stored beside it.
type Show struct {
	models.TVShow
	Critics *wikidata.MovieEnrichment
}

// mazeShow is a series as TVmaze describes it.
type mazeShow struct {
	URL, Name, Type          string
	Genres                   []string
	Status, Premiered, Ended string
	Summary                  string // HTML
	Rating                   struct{ Average float64 }
	Image                    mazePicture
	WebChannel               *struct {
		Name    string
		Country *struct{ Code string }
	}
	Embedded struct {
		Seasons []struct {
			Premiere string `json:"premiereDate"`
			Episodes int    `json:"episodeOrder"`
		}
		Images []struct {
			Type        string
			Resolutions struct{ Original struct{ URL string } }
		}
	} `json:"_embedded"`
}

type mazePicture struct{ Original string }

// Originals of a service are in its subscription, everywhere that it is. The names and numbers are
// those of TMDB.
var services = map[string]models.Provider{
	"Netflix":     {ProviderID: 8, ProviderName: "Netflix"},
	"Prime Video": {ProviderID: 9, ProviderName: "Amazon Prime Video"},
	"Disney+":     {ProviderID: 337, ProviderName: "Disney Plus"},
	"Apple TV":    {ProviderID: 350, ProviderName: "Apple TV"},
	"Apple TV+":   {ProviderID: 350, ProviderName: "Apple TV"},
}

const serviceCountry = "US"

var mazeNumber = regexp.MustCompile(`^[0-9]+$`)

// Shows returns those of the series that both Wikidata and TVmaze know. An error is as with Movies.
func (s *Source) Shows(ctx context.Context, titles []tmdb.Popular) ([]*Show, error) {
	items, err := s.items(ctx, "P4983", titles)
	if err != nil {
		return nil, err
	}
	var names, things []string
	for _, item := range items {
		names = append(names, item.Items("P136")...)
		names = append(names, item.Items("P921")...)
		names = append(names, characters(item)...)
		things = append(things, item.Items("P170")...)
		things = append(things, item.Items("P364")...)
		things = append(things, first(item.Items("P161"), maxCast)...)
	}
	if err := s.learnNames(ctx, names); err != nil {
		return nil, err
	}
	if err := s.learnThings(ctx, things); err != nil {
		return nil, err
	}

	var shows []*Show
	for _, t := range titles {
		item := items[t.ID]
		number := item.Text("P8600")
		if !mazeNumber.MatchString(number) || forAdults(s.namesOf(item.Items("P136"))) {
			continue
		}
		var maze mazeShow
		found, err := s.get(ctx, "https://api.tvmaze.com/shows/"+number+"?embed[]=seasons&embed[]=images", &maze)
		if err != nil {
			return nil, err
		}
		if !found || forAdults(maze.Genres) {
			continue
		}
		v, err := s.videos(ctx, item)
		if err != nil {
			return nil, err
		}
		shows = append(shows, s.show(t, item, maze, v.trailer, time.Now()))
	}
	return shows, nil
}

func (s *Source) show(t tmdb.Popular, item wikidata.Item, maze mazeShow, trailer string, now time.Time) *Show {
	show := &Show{Critics: item.Critics()}
	show.TMDBID, show.Popularity, show.Source, show.WikidataID = int64(t.ID), t.Popularity, openSource, item.ID
	show.OriginalName, show.OriginalLanguage = s.originalTitle(item)
	if show.Name = item.Name(); show.Name == "" {
		show.Name = maze.Name
	}
	if show.Overview = plain(maze.Summary); show.Overview != "" {
		show.OverviewURL = maze.URL
	}
	show.FirstAirDate, show.LastAirDate, show.VoteAverage = maze.Premiered, maze.Ended, maze.Rating.Average
	show.Status = map[string]string{"Running": "Returning Series", "To Be Determined": "Returning Series",
		"Ended": "Ended", "In Development": "In Production"}[maze.Status]
	for _, season := range maze.Embedded.Seasons {
		if season.Premiere != "" && season.Premiere <= now.Format(time.DateOnly) {
			show.NumberOfSeasons++
			show.NumberOfEpisodes += season.Episodes
		}
	}

	show.PosterPath, show.TrailerYouTubeKey = maze.Image.Original, trailer
	for _, picture := range maze.Embedded.Images {
		if picture.Type == "background" {
			show.BackdropPath = picture.Resolutions.Original.URL
			break
		}
	}

	kinds := s.namesOf(item.Items("P136"))
	show.Genres = genres(append(maze.Genres, maze.Type), showGenres)
	if len(show.Genres) == 0 {
		show.Genres = genres(kinds, showGenres)
	}
	show.Themes = themes(s.namesOf(item.Items("P921")), append(kinds, maze.Genres...), showGenres)
	show.Cast, show.Creators = s.cast(item), s.people(item.Items("P170"))

	if channel := maze.WebChannel; channel != nil && (channel.Country == nil || channel.Country.Code == serviceCountry) {
		if service, ok := services[channel.Name]; ok {
			service.Type, service.Country = "flatrate", serviceCountry
			show.Providers, show.ProvidersCountry = []models.Provider{service}, serviceCountry
		}
	}
	return show
}
