package opendata

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

// Items of Wikidata that the loader has to know by themselves.
const (
	minutes = "Q7727"
	hours   = "Q25235"
	dollars = "Q4917"
	english = "Q1860"
	trailer = "Q622550" // the role of a video

	pornographicFilm = "Q185529"
	eroticFilm       = "Q599558"
)

// Movie is a film with what is stored beside it.
type Movie struct {
	models.Movie
	Critics    *wikidata.MovieEnrichment
	Influences []wikidata.InfluenceWithLabels // on its directors
}

// Movies returns those of the films about which Wikidata knows enough. An error means that one of the
// sources gave no answer, and then none of the films is told: half a film would replace a whole one.
func (s *Source) Movies(ctx context.Context, titles []tmdb.Popular) ([]*Movie, error) {
	items, err := s.items(ctx, "P4947", titles)
	if err != nil {
		return nil, err
	}
	var names, things []string
	for _, item := range items {
		for _, property := range []string{"P31", "P136", "P921", "P1657", "P166", "P1411"} {
			names = append(names, item.Items(property)...)
			for _, c := range item.All(property) {
				names = append(names, c.Qualifier("P1346").Item())
			}
		}
		names = append(names, characters(item)...)
		things = append(things, item.Items("P57")...)
		things = append(things, item.Items("P364")...)
		things = append(things, first(item.Items("P161"), maxCast)...)
	}
	if err := s.learnNames(ctx, names); err != nil {
		return nil, err
	}
	if err := s.learnThings(ctx, things); err != nil {
		return nil, err
	}
	var influencers []string
	for _, item := range items {
		for _, id := range item.Items("P57") {
			influencers = append(influencers, s.things[id].influencedBy...)
		}
	}
	if err := s.learnThings(ctx, influencers); err != nil {
		return nil, err
	}
	texts, err := s.introductions(ctx, items)
	if err != nil {
		return nil, err
	}

	var movies []*Movie
	asked, shown := 0, 0
	for _, t := range titles {
		item, ok := items[t.ID]
		if !ok || !s.isFilm(item) {
			continue
		}
		videos, err := s.videos(ctx, item)
		if err != nil {
			return nil, err
		}
		asked, shown = asked+videos.asked, shown+videos.shown
		if movie := s.movie(t, item, texts[item.ID], videos); movie.Title != "" {
			movies = append(movies, movie)
		}
	}
	if asked >= 10 && shown == 0 {
		return nil, fmt.Errorf("YouTube shows none of %d videos: it answers us no more", asked)
	}
	return movies, nil
}

func (s *Source) movie(t tmdb.Popular, item wikidata.Item, text string, v videos) *Movie {
	m := &Movie{Critics: item.Critics()}
	m.TMDBID, m.Popularity, m.Source, m.WikidataID, m.IMDbID = int64(t.ID), t.Popularity, openSource, item.ID, item.Text("P345")
	m.OriginalTitle, m.OriginalLanguage = s.originalTitle(item)
	if m.Title = item.Name(); m.Title == "" {
		m.Title = m.OriginalTitle
	}
	if text != "" {
		m.Overview, m.OverviewURL = text, articleURL(item)
	}
	m.ReleaseDate = released(item, time.Now().Year())
	for _, c := range item.All("P2047") {
		length, unit := c.Amount()
		if unit == hours {
			length *= 60
		}
		if unit == minutes || unit == hours {
			m.Runtime = int(length + 0.5)
			break
		}
	}
	m.Budget, m.Revenue = most(item.All("P2130")), most(item.All("P2142"))
	for _, name := range s.namesOf(item.Items("P1657")) {
		if slices.Contains([]string{"G", "PG", "PG-13", "R", "NC-17"}, name) {
			m.Certification = name
			break
		}
	}

	kinds := s.namesOf(item.Items("P136"))
	m.Genres = genres(append(s.namesOf(item.Items("P31")), kinds...), filmGenres)
	m.Themes = themes(s.namesOf(item.Items("P921")), kinds, filmGenres)
	m.Cast, m.Directors = s.cast(item), s.people(item.Items("P57"))
	for _, director := range item.Items("P57") {
		for _, id := range s.things[director].influencedBy {
			if by := s.things[id]; by.directs && by.name != "" && s.things[director].name != "" {
				m.Influences = append(m.Influences, wikidata.InfluenceWithLabels{DirectorName: s.things[director].name, InfluencerName: by.name})
			}
		}
	}
	m.Critics.WikidataID = item.ID
	m.Critics.Awards = append(s.awards(item, "P166", false), s.awards(item, "P1411", true)...)

	m.TrailerYouTubeKey = v.trailer
	poster := commons(item.Text("P3383"), posterWidth)
	switch {
	case v.poster != "":
		m.PosterPath = frame(v.poster) + "#poster"
	case poster != "":
		m.PosterPath = poster
	case v.still != "":
		m.PosterPath = frame(v.still)
	}
	switch {
	case v.still != "":
		m.BackdropPath = frame(v.still)
	case v.poster != "":
		m.BackdropPath = frame(v.poster)
	}
	return m
}

// isFilm leaves out the games and shows that have the number of a film, and what is not for
// everybody.
func (s *Source) isFilm(item wikidata.Item) bool {
	kinds := item.Items("P136")
	if slices.Contains(kinds, pornographicFilm) || slices.Contains(kinds, eroticFilm) || forAdults(s.namesOf(kinds)) {
		return false
	}
	return slices.ContainsFunc(s.namesOf(item.Items("P31")), func(name string) bool { return strings.Contains(name, "film") })
}

func characters(item wikidata.Item) []string {
	var ids []string
	for _, c := range first(item.All("P161"), maxCast) {
		if id := c.Qualifier("P453").Item(); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *Source) awards(item wikidata.Item, property string, nominations bool) []models.Award {
	var awards []models.Award
	for _, c := range item.All(property) {
		if name := s.names[c.Item()]; name != "" {
			award := models.Award{WikidataID: c.Item(), AwardName: name, IsNomination: nominations,
				RecipientName: s.names[c.Qualifier("P1346").Item()]}
			if year := c.Qualifier("P585").Date(); year != "" {
				fmt.Sscan(year[:4], &award.Year)
			}
			awards = append(awards, award)
		}
	}
	return awards
}

// released returns the first day on which a film was shown. Of older films a year is enough. For a
// new one it would say that the film is there already.
func released(item wikidata.Item, thisYear int) string {
	day, year := "", ""
	for _, c := range item.All("P577") {
		switch date := c.Date(); {
		case len(date) == 10 && (day == "" || date < day):
			day = date
		case len(date) >= 4 && (year == "" || date[:4] < year):
			year = date[:4]
		}
	}
	if day != "" || year >= fmt.Sprint(thisYear) {
		return day
	}
	return year
}

// most returns the largest of some amounts of dollars. The takings of a film are there for single
// countries and for the world.
func most(claims []wikidata.Claim) int64 {
	most := 0.0
	for _, c := range claims {
		if amount, unit := c.Amount(); unit == dollars {
			most = max(most, amount)
		}
	}
	return int64(most)
}

// videos is what YouTube has about a title.
type videos struct {
	trailer string // the key of a trailer that other pages may show
	still   string // the key of the video whose frame is a wide picture
	poster  string // the key of the video whose frame has the poster in the middle

	asked, shown int
}

var videoKey = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// videos looks for a trailer, and for the film in YouTube's own shop, whose frame is the poster.
func (s *Source) videos(ctx context.Context, item wikidata.Item) (v videos, err error) {
	claims := item.All("P1651")
	rank := func(c wikidata.Claim) int {
		language := c.Qualifier("P407").Item()
		switch {
		case c.Qualifier("P3831").Item() != trailer:
			return 1
		case language == "" || language == english:
			return 0
		}
		return 2
	}
	slices.SortStableFunc(claims, func(a, b wikidata.Claim) int { return rank(a) - rank(b) })
	for _, c := range first(claims, 4) {
		key := c.Text()
		if !videoKey.MatchString(key) || v.trailer != "" && v.poster != "" {
			continue
		}
		var video struct {
			Title  string
			Author string `json:"author_name"`
		}
		shown, err := s.get(ctx, "https://www.youtube.com/oembed?format=json&url="+url.QueryEscape("https://www.youtube.com/watch?v="+key), &video)
		if err != nil {
			return v, err
		}
		if v.asked++; !shown {
			continue
		}
		v.shown++
		inShop, title := strings.HasPrefix(video.Author, "YouTube Movies"), strings.ToLower(video.Title)
		isTrailer := !inShop && (c.Qualifier("P3831").Item() == trailer || strings.Contains(title, "trailer") || strings.Contains(title, "teaser"))
		if !isTrailer && !inShop || isTrailer && v.trailer != "" || inShop && v.poster != "" {
			continue
		}
		wide, err := s.get(ctx, frame(key), nil)
		if err != nil {
			return v, err
		}
		if isTrailer {
			v.trailer = key
			if wide {
				v.still = key
			}
		} else if wide {
			v.poster = key
		}
	}
	return v, nil
}

// frame returns the address of the picture of a video, 1280 x 720. Old videos have none.
func frame(key string) string { return "https://i.ytimg.com/vi/" + key + "/hq720.jpg" }
