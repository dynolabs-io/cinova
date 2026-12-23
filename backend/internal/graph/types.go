package graph

import "github.com/dynolabs-io/cinova/backend/internal/models"

// SearchFilter says which films and shows a search is about. Empty fields do not filter.
type SearchFilter struct {
	MediaType  string     // "movie" or "tv"
	Title      string     // part of the title
	Genres     [][]string // all of them, each given as its possible names
	Topics     []string   // at least one, as a theme, a mood or in the text
	People     []string   // all of them, as actor, director or creator
	Providers  []string   // at least one
	MinYear    int
	MaxYear    int
	MinRating  float64 // 0 to 10
	MaxRuntime int     // minutes, films only
}

// ChatFilters holds intent extracted by the AI from the conversation.
type ChatFilters struct {
	Genres     []string
	Themes     []string
	Moods      []string
	Providers  []string
	Directors  []string // director name substrings (case-insensitive)
	Actors     []string // actor name substrings (case-insensitive)
	Language   string   // ISO 639-1 language code e.g. "tr", "fr", "ja"
	MaxRuntime int
	MinYear    int
	MaxYear    int
	MinScore   float64
	ExcludeIDs []int64
}

// UserChatContext holds personalisation data injected into the chat prompt.
type UserChatContext struct {
	TopThemes   []string // top 5 themes from rated/saved history
	SavedTitles []string // last 5 saved movie titles
}

// HomeSeed is a film the user liked or saved, used to find similar ones.
type HomeSeed struct {
	TMDBID int64
	Title  string
	Rated  bool // false when it was only saved
}

// SimilarMovie is a film with the themes (or, without any, genres) it shares with a seed.
type SimilarMovie struct {
	models.Movie
	Shared []string
}

// AwardedMovie is a film with the names of the awards it won.
type AwardedMovie struct {
	models.Movie
	Awards []string
}

// personWithFilmography is the response shape for GetPerson.
type personWithFilmography struct {
	Person      models.Person      `json:"person"`
	Filmography []filmographyEntry `json:"filmography"`
}

type filmographyEntry struct {
	TMDBID      int64   `json:"tmdb_id"`
	Title       string  `json:"title"`
	PosterPath  string  `json:"poster_path,omitempty"`
	CinovaScore float64 `json:"cinova_score,omitempty"`
	Year        string  `json:"year,omitempty"`
	Role        string  `json:"role"` // "ACTED_IN" or "DIRECTED"
}

// QualityReport is returned by SampleQuality and summarises field completeness.
type QualityReport struct {
	Sampled          int
	MissingTitle     int
	MissingOverview  int
	ZeroCinovaScore  int
	MissingProviders int
	MissingPlot      int // has wikidata_id but no plot_summary
	MissingSynopsis  int
	MissingEditorial int
	MissingThemes    int
	MissingMoods     int
	// Computed
	PassRate float64 // 0–1
}

// AssessmentReport holds quality metrics for fully-enriched titles.
// It only covers titles where cinova_synopsis is populated (phase 2 complete).
type AssessmentReport struct {
	// Counts
	TotalEnriched int
	Sampled       int

	// Phase-1 fields (should be ~100% for enriched titles)
	MissingTitle     int
	MissingOverview  int
	ZeroCinovaScore  int
	MissingProviders int
	MissingPlot      int // has wikidata_id but no plot_summary

	// Phase-2 fields (these are the filter condition, so synopsis always 100%)
	MissingEditorial int
	MissingThemes    int
	MissingMoods     int

	// Content quality
	EditorialTooShort int // < 150 words
	EditorialTooLong  int // > 250 words
	SynopsisTooShort  int // < 3 sentences

	// Per-field pass rates (0–1)
	PassRatePhase1  float64
	PassRatePhase2  float64
	PassRateContent float64
	PassRateOverall float64
}

// dropNominationsOfWinners removes the nomination of a film that also won the same award.
func dropNominationsOfWinners(winners []models.AwardWinner) []models.AwardWinner {
	won := make(map[int64]bool)
	for _, w := range winners {
		if !w.IsNomination {
			won[w.TMDBID] = true
		}
	}
	out := make([]models.AwardWinner, 0, len(winners))
	for _, w := range winners {
		if w.IsNomination && won[w.TMDBID] {
			continue
		}
		out = append(out, w)
	}
	return out
}
