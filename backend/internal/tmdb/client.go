package tmdb

import (
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
)

const (
	baseURL    = "https://api.themoviedb.org/3"
	exportsURL = "https://files.tmdb.org/p/exports"
	// TMDB rate limit: 40 requests per 10 seconds
	rateLimitDelay = 250 * time.Millisecond
)

// Client is a TMDB API v3 HTTP client.
type Client struct {
	apiKey     string
	httpClient *http.Client
}

// NewClient creates a TMDB client with the given API key.
func NewClient(apiKey string) *Client {
	return &Client{
		apiKey: apiKey,
		httpClient: &http.Client{
			Transport: telemetry.Outgoing{},
			Timeout: 30 * time.Second,
		},
	}
}

// ---- TMDB response structs ----

// TMDBMovie is the full movie details response from TMDB.
type TMDBMovie struct {
	ID                  int                   `json:"id"`
	IMDbID              string                `json:"imdb_id"`
	Title               string                `json:"title"`
	OriginalTitle       string                `json:"original_title"`
	Tagline             string                `json:"tagline"`
	Overview            string                `json:"overview"`
	ReleaseDate         string                `json:"release_date"`
	Runtime             int                   `json:"runtime"`
	VoteAverage         float64               `json:"vote_average"`
	VoteCount           int64                 `json:"vote_count"`
	Popularity          float64               `json:"popularity"`
	Budget              int64                 `json:"budget"`
	Revenue             int64                 `json:"revenue"`
	PosterPath          string                `json:"poster_path"`
	BackdropPath        string                `json:"backdrop_path"`
	OriginalLanguage    string                `json:"original_language"`
	SpokenLanguages     []tmdbLanguage        `json:"spoken_languages"`
	BelongsToCollection *tmdbCollection       `json:"belongs_to_collection,omitempty"`
	Adult               bool                  `json:"adult"`
	Genres              []tmdbGenre           `json:"genres"`
	Credits             *tmdbCredits          `json:"credits,omitempty"`
	Keywords            *tmdbKeywords         `json:"keywords,omitempty"`
	ReleaseDates        *tmdbReleaseDatesRoot `json:"release_dates,omitempty"`
	Videos              *tmdbVideosRoot       `json:"videos,omitempty"`
	WatchProviders      *tmdbWatchRoot        `json:"watch/providers,omitempty"`
	Similar             *tmdbMoviePage        `json:"similar,omitempty"`
	ExternalIDs         *tmdbExternalIDs      `json:"external_ids,omitempty"`
}

// ToModel converts a TMDBMovie to a models.Movie.
func (t *TMDBMovie) ToModel() *models.Movie {
	wikidataID := ""
	if t.ExternalIDs != nil {
		wikidataID = t.ExternalIDs.WikidataID
	}

	m := &models.Movie{
		TMDBID:           int64(t.ID),
		IMDbID:           t.IMDbID,
		WikidataID:       wikidataID,
		Title:            t.Title,
		OriginalTitle:    t.OriginalTitle,
		Tagline:          t.Tagline,
		Overview:         t.Overview,
		ReleaseDate:      t.ReleaseDate,
		Runtime:          t.Runtime,
		VoteAverage:      t.VoteAverage,
		VoteCount:        t.VoteCount,
		Popularity:       t.Popularity,
		Budget:           t.Budget,
		Revenue:          t.Revenue,
		PosterPath:       t.PosterPath,
		BackdropPath:     t.BackdropPath,
		OriginalLanguage: t.OriginalLanguage,
		Adult:            t.Adult,
	}

	for _, g := range t.Genres {
		m.Genres = append(m.Genres, models.Genre{ID: int64(g.ID), Name: g.Name})
	}

	for _, l := range t.SpokenLanguages {
		if l.Name != "" {
			m.SpokenLanguages = append(m.SpokenLanguages, l.Name)
		}
	}

	if t.BelongsToCollection != nil {
		m.CollectionID = int64(t.BelongsToCollection.ID)
		m.CollectionName = t.BelongsToCollection.Name
	}

	if t.Keywords != nil {
		for _, kw := range t.Keywords.Keywords {
			m.Keywords = append(m.Keywords, models.Keyword{ID: int64(kw.ID), Name: kw.Name})
		}
	}

	// US theatrical certification
	if t.ReleaseDates != nil {
		for _, entry := range t.ReleaseDates.Results {
			if entry.Iso31661 != "US" {
				continue
			}
			for _, rd := range entry.ReleaseDates {
				if rd.Type == 3 && rd.Certification != "" { // 3 = Theatrical
					m.Certification = rd.Certification
					break
				}
			}
			break
		}
	}

	// First official YouTube trailer (fall back to teaser)
	if t.Videos != nil {
		var teaserKey string
		for _, v := range t.Videos.Results {
			if v.Site != "YouTube" {
				continue
			}
			if v.Type == "Trailer" && v.Official {
				m.TrailerYouTubeKey = v.Key
				break
			}
			if v.Type == "Teaser" && v.Official && teaserKey == "" {
				teaserKey = v.Key
			}
		}
		if m.TrailerYouTubeKey == "" {
			m.TrailerYouTubeKey = teaserKey
		}
	}

	if t.Credits != nil {
		for _, c := range t.Credits.Cast {
			if c.Order > 10 {
				continue // limit to top billed cast
			}
			m.Cast = append(m.Cast, models.Person{
				TMDBID:      int64(c.ID),
				Name:        c.Name,
				ProfilePath: c.ProfilePath,
				Role:        c.Character,
				Order:       c.Order,
			})
		}
		for _, cr := range t.Credits.Crew {
			person := models.Person{
				TMDBID:      int64(cr.ID),
				Name:        cr.Name,
				ProfilePath: cr.ProfilePath,
				Job:         cr.Job,
				Department:  cr.Department,
			}
			switch cr.Job {
			case "Director":
				m.Directors = append(m.Directors, person)
			case "Writer", "Screenplay", "Story", "Author":
				m.Writers = append(m.Writers, person)
			case "Producer", "Executive Producer":
				m.Producers = append(m.Producers, person)
			}
		}
	}

	return m
}

// ProvidersForCountry returns the offers in a country, from the watch/providers that came with this
// film. told is false when the answer has no such part: that is not the same as no offers.
func (t *TMDBMovie) ProvidersForCountry(country string) (offers []models.Provider, told bool) {
	return extractProviders(t.WatchProviders, country)
}

// TMDBShow is the full TV show details response from TMDB.
type TMDBShow struct {
	ID               int              `json:"id"`
	Name             string           `json:"name"`
	OriginalName     string           `json:"original_name"`
	Tagline          string           `json:"tagline"`
	Overview         string           `json:"overview"`
	FirstAirDate     string           `json:"first_air_date"`
	LastAirDate      string           `json:"last_air_date"`
	NumberOfSeasons  int              `json:"number_of_seasons"`
	NumberOfEpisodes int              `json:"number_of_episodes"`
	VoteAverage      float64          `json:"vote_average"`
	VoteCount        int64            `json:"vote_count"`
	Popularity       float64          `json:"popularity"`
	PosterPath       string           `json:"poster_path"`
	BackdropPath     string           `json:"backdrop_path"`
	OriginalLanguage string           `json:"original_language"`
	Status           string           `json:"status"`
	Genres           []tmdbGenre      `json:"genres"`
	CreatedBy        []tmdbCreator    `json:"created_by"`
	Credits          *tmdbCredits     `json:"credits,omitempty"`
	Keywords         *tmdbTVKeywords  `json:"keywords,omitempty"`
	Videos           *tmdbVideosRoot  `json:"videos,omitempty"`
	WatchProviders   *tmdbWatchRoot   `json:"watch/providers,omitempty"`
	ExternalIDs      *tmdbExternalIDs `json:"external_ids,omitempty"`
}

// ToModel converts a TMDBShow to a models.TVShow.
func (t *TMDBShow) ToModel() *models.TVShow {
	tvWikidataID := ""
	if t.ExternalIDs != nil {
		tvWikidataID = t.ExternalIDs.WikidataID
	}

	show := &models.TVShow{
		TMDBID:           int64(t.ID),
		WikidataID:       tvWikidataID,
		Name:             t.Name,
		OriginalName:     t.OriginalName,
		Tagline:          t.Tagline,
		Overview:         t.Overview,
		FirstAirDate:     t.FirstAirDate,
		LastAirDate:      t.LastAirDate,
		NumberOfSeasons:  t.NumberOfSeasons,
		NumberOfEpisodes: t.NumberOfEpisodes,
		VoteAverage:      t.VoteAverage,
		VoteCount:        t.VoteCount,
		Popularity:       t.Popularity,
		PosterPath:       t.PosterPath,
		BackdropPath:     t.BackdropPath,
		OriginalLanguage: t.OriginalLanguage,
		Status:           t.Status,
	}

	for _, g := range t.Genres {
		show.Genres = append(show.Genres, models.Genre{ID: int64(g.ID), Name: g.Name})
	}

	if t.Keywords != nil {
		for _, kw := range t.Keywords.Results {
			show.Keywords = append(show.Keywords, models.Keyword{ID: int64(kw.ID), Name: kw.Name})
		}
	}

	// First official YouTube trailer (fall back to teaser) — same logic as movies
	if t.Videos != nil {
		var teaserKey string
		for _, v := range t.Videos.Results {
			if v.Site != "YouTube" {
				continue
			}
			if v.Type == "Trailer" && v.Official {
				show.TrailerYouTubeKey = v.Key
				break
			}
			if v.Type == "Teaser" && v.Official && teaserKey == "" {
				teaserKey = v.Key
			}
		}
		if show.TrailerYouTubeKey == "" {
			show.TrailerYouTubeKey = teaserKey
		}
	}

	for _, c := range t.CreatedBy {
		show.Creators = append(show.Creators, models.Person{
			TMDBID: int64(c.ID),
			Name:   c.Name,
		})
	}

	if t.Credits != nil {
		for _, c := range t.Credits.Cast {
			if c.Order > 10 {
				continue
			}
			show.Cast = append(show.Cast, models.Person{
				TMDBID:      int64(c.ID),
				Name:        c.Name,
				ProfilePath: c.ProfilePath,
				Role:        c.Character,
				Order:       c.Order,
			})
		}
	}

	return show
}

// ProvidersForCountry is the same for a show.
func (t *TMDBShow) ProvidersForCountry(country string) (offers []models.Provider, told bool) {
	return extractProviders(t.WatchProviders, country)
}

// extractProviders takes an answer without any country for none at all: TMDB sends such answers also
// for titles that have offers, and a load would delete those.
func extractProviders(root *tmdbWatchRoot, country string) ([]models.Provider, bool) {
	if root == nil || len(root.Results) == 0 {
		return nil, false
	}
	var out []models.Provider
	for _, p := range root.Results[country].offers() {
		out = append(out, models.Provider{
			ProviderID: int64(p.ProviderID), ProviderName: p.ProviderName, LogoPath: p.LogoPath,
			DisplayPriority: p.DisplayPriority, Type: p.Type, Country: country,
		})
	}
	return out, true
}

// TMDBProvider represents a single streaming provider in TMDB's watch/providers response.
type TMDBProvider struct {
	ProviderID      int    `json:"provider_id"`
	ProviderName    string `json:"provider_name"`
	LogoPath        string `json:"logo_path"`
	DisplayPriority int    `json:"display_priority"`
	Type            string `json:"-"` // set by offers: "flatrate" (a subscription), "free", "ads", "rent", "buy"
}

// ---- Private TMDB structs ----

type tmdbGenre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type tmdbCredits struct {
	Cast []tmdbCastMember `json:"cast"`
	Crew []tmdbCrewMember `json:"crew"`
}

type tmdbCastMember struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Character   string `json:"character"`
	ProfilePath string `json:"profile_path"`
	Order       int    `json:"order"`
}

type tmdbCrewMember struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Job         string `json:"job"`
	Department  string `json:"department"`
	ProfilePath string `json:"profile_path"`
}

type tmdbCreator struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type tmdbKeywords struct {
	Keywords []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"keywords"`
}

// tmdbTVKeywords handles TV show keywords (TMDB uses "results" key instead of "keywords").
type tmdbTVKeywords struct {
	Results []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"results"`
}

type tmdbCollection struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type tmdbExternalIDs struct {
	WikidataID string `json:"wikidata_id"`
	IMDbID     string `json:"imdb_id"`
}

type tmdbLanguage struct {
	Iso6391 string `json:"iso_639_1"`
	Name    string `json:"english_name"`
}

type tmdbReleaseDatesRoot struct {
	Results []tmdbReleaseDateEntry `json:"results"`
}

type tmdbReleaseDateEntry struct {
	Iso31661     string            `json:"iso_3166_1"`
	ReleaseDates []tmdbReleaseDate `json:"release_dates"`
}

type tmdbReleaseDate struct {
	Certification string `json:"certification"`
	Type          int    `json:"type"` // 3 = Theatrical
}

type tmdbVideosRoot struct {
	Results []tmdbVideo `json:"results"`
}

type tmdbVideo struct {
	Key      string `json:"key"`
	Site     string `json:"site"`
	Type     string `json:"type"` // "Trailer", "Teaser", "Clip"
	Official bool   `json:"official"`
}

type tmdbWatchRoot struct {
	Results map[string]tmdbCountryProviders `json:"results"`
}

type tmdbCountryProviders struct {
	Flatrate []TMDBProvider `json:"flatrate"`
	Free     []TMDBProvider `json:"free"`
	Ads      []TMDBProvider `json:"ads"`
	Rent     []TMDBProvider `json:"rent"`
	Buy      []TMDBProvider `json:"buy"`
}

// offers returns everything that a title is offered as in a country. A service is there once for
// each type of its offers.
func (c tmdbCountryProviders) offers() []TMDBProvider {
	var out []TMDBProvider
	for _, group := range []struct {
		offerType string
		providers []TMDBProvider
	}{{"flatrate", c.Flatrate}, {"free", c.Free}, {"ads", c.Ads}, {"rent", c.Rent}, {"buy", c.Buy}} {
		for _, p := range group.providers {
			p.Type = group.offerType
			out = append(out, p)
		}
	}
	return out
}

type tmdbMoviePage struct {
	Results []struct {
		ID int `json:"id"`
	} `json:"results"`
}

type tmdbTrendingPage struct {
	Results []struct {
		ID        int    `json:"id"`
		MediaType string `json:"media_type"`
	} `json:"results"`
}

type tmdbBulkEntry struct {
	ID         int     `json:"id"`
	Original   string  `json:"original_title"`
	Popularity float64 `json:"popularity"`
	Adult      bool    `json:"adult"`
}

// ---- Public API methods ----

// GetMovieDetails fetches full movie details with credits, keywords, watch/providers, similar, release_dates, and videos.
func (c *Client) GetMovieDetails(ctx context.Context, id int) (*TMDBMovie, error) {
	url := fmt.Sprintf("%s/movie/%d?api_key=%s&append_to_response=credits,keywords,watch/providers,similar,release_dates,videos,external_ids", baseURL, id, c.apiKey)
	var result TMDBMovie
	if err := c.get(ctx, url, &result); err != nil {
		return nil, fmt.Errorf("GetMovieDetails(%d): %w", id, err)
	}
	return &result, nil
}

// GetTVDetails fetches full TV show details with credits, keywords, watch/providers, and videos.
func (c *Client) GetTVDetails(ctx context.Context, id int) (*TMDBShow, error) {
	url := fmt.Sprintf("%s/tv/%d?api_key=%s&append_to_response=credits,keywords,watch/providers,videos,external_ids", baseURL, id, c.apiKey)
	var result TMDBShow
	if err := c.get(ctx, url, &result); err != nil {
		return nil, fmt.Errorf("GetTVDetails(%d): %w", id, err)
	}
	return &result, nil
}

// GetTrendingMovies fetches the list of trending movie IDs for the given page.
func (c *Client) GetTrendingMovies(ctx context.Context, page int) ([]int, error) {
	url := fmt.Sprintf("%s/trending/movie/day?api_key=%s&page=%d", baseURL, c.apiKey, page)
	var result tmdbTrendingPage
	if err := c.get(ctx, url, &result); err != nil {
		return nil, fmt.Errorf("GetTrendingMovies(page=%d): %w", page, err)
	}
	ids := make([]int, 0, len(result.Results))
	for _, r := range result.Results {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

// bulkIDs returns the IDs of an export to keep.
func (c *Client) bulkIDs(ctx context.Context, name string, keep func(tmdbBulkEntry) bool) ([]int, error) {
	var ids []int
	err := c.readExport(ctx, name, func(entry tmdbBulkEntry) {
		if keep(entry) {
			ids = append(ids, entry.ID)
		}
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// Popular is a title in an export with its popularity.
type Popular struct {
	ID         int
	Popularity float64
}

// GetMostPopular returns the most popular titles of the given type ("movie" or "tv"), the first
// ones first. It needs no API key: the exports are open to everybody.
func (c *Client) GetMostPopular(ctx context.Context, mediaType string, limit int) ([]Popular, error) {
	name := "movie_ids"
	if mediaType == "tv" {
		name = "tv_series_ids"
	}
	var titles []Popular
	cut := func() {
		slices.SortFunc(titles, func(a, b Popular) int {
			return cmp.Or(cmp.Compare(b.Popularity, a.Popularity), cmp.Compare(a.ID, b.ID))
		})
		titles = titles[:min(limit, len(titles))]
	}
	err := c.readExport(ctx, name, func(entry tmdbBulkEntry) {
		if entry.ID <= 0 || entry.Adult {
			return
		}
		if titles = append(titles, Popular{entry.ID, entry.Popularity}); len(titles) >= 2*limit+1000 {
			cut() // the whole list has more than a million
		}
	})
	if err != nil {
		return nil, err
	}
	cut()
	return titles, nil
}

// readExport downloads yesterday's export (today's may not be ready yet) and takes each title of it.
func (c *Client) readExport(ctx context.Context, name string, take func(tmdbBulkEntry)) error {
	url := fmt.Sprintf("%s/%s_%s.json.gz", exportsURL, name, time.Now().UTC().AddDate(0, 0, -1).Format("01_02_2006"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("TMDB export %s: %w", name, err)
	}
	client := *c.httpClient
	client.Timeout = 10 * time.Minute // the file has more than a million lines
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("TMDB export %s: %w", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("TMDB export %s returned status %d", name, resp.StatusCode)
	}
	gzr, err := gzip.NewReader(resp.Body)
	if err != nil {
		return fmt.Errorf("TMDB export %s: %w", name, err)
	}
	defer gzr.Close()

	titles := 0
	for decoder := json.NewDecoder(gzr); ; titles++ {
		var entry tmdbBulkEntry
		err := decoder.Decode(&entry)
		if err == io.EOF {
			return nil
		}
		if typeErr := (*json.UnmarshalTypeError)(nil); errors.As(err, &typeErr) {
			continue // only this line is unusual
		}
		if err != nil { // the decoder cannot go on after any other error
			return fmt.Errorf("TMDB export %s after %d titles: %w", name, titles, err)
		}
		take(entry)
	}
}

// GetBulkMovieIDs downloads the TMDB daily export file and returns movie IDs
// with popularity >= minPopularity. Use minPopularity=0 for all IDs.
// The export file is a gzipped JSONL file at http://files.tmdb.org/p/exports/movie_ids_MM_DD_YYYY.json.gz
func (c *Client) GetBulkMovieIDs(ctx context.Context, minPopularity float64) ([]int, error) {
	return c.bulkIDs(ctx, "movie_ids", func(e tmdbBulkEntry) bool {
		return e.ID > 0 && !e.Adult && (minPopularity <= 0 || e.Popularity >= minPopularity)
	})
}

// GetWatchProviders returns streaming providers for a title by media type ("movie" or "tv").
// Returns a map of country code → []TMDBProvider with Type set to the offer type.
func (c *Client) GetWatchProviders(ctx context.Context, id int, mediaType string) (map[string][]TMDBProvider, error) {
	url := fmt.Sprintf("%s/%s/%d/watch/providers?api_key=%s", baseURL, mediaType, id, c.apiKey)
	var root tmdbWatchRoot
	if err := c.get(ctx, url, &root); err != nil {
		return nil, fmt.Errorf("GetWatchProviders(%s/%d): %w", mediaType, id, err)
	}
	if root.Results == nil { // after a first check without services, all of them would be news
		return nil, fmt.Errorf("GetWatchProviders(%s/%d): the answer tells nothing about offers", mediaType, id)
	}

	result := make(map[string][]TMDBProvider, len(root.Results))
	for countryCode, cp := range root.Results {
		result[countryCode] = cp.offers()
	}

	return result, nil
}

// ---- Internal helpers ----

// ErrNotFound means that TMDB has no such title, for example because it was deleted.
var ErrNotFound = errors.New("not found (404)")

// withoutURL drops the request URL from an error of net/http. The URL contains
// the API key, and these errors are logged.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

func (c *Client) get(ctx context.Context, requestURL string, dst interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", withoutURL(err))
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("http get: %w", withoutURL(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("rate limited (429)")
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("unexpected status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// GetTVShowDetails is an alias for GetTVDetails for consistent naming.
func (c *Client) GetTVShowDetails(ctx context.Context, id int) (*TMDBShow, error) {
	return c.GetTVDetails(ctx, id)
}

// GetTrendingTVShows fetches trending TV show IDs for the given page.
func (c *Client) GetTrendingTVShows(ctx context.Context, page int) ([]int, error) {
	url := fmt.Sprintf("%s/trending/tv/day?api_key=%s&page=%d", baseURL, c.apiKey, page)
	var result tmdbTrendingPage
	if err := c.get(ctx, url, &result); err != nil {
		return nil, fmt.Errorf("GetTrendingTVShows(page=%d): %w", page, err)
	}
	ids := make([]int, 0, len(result.Results))
	for _, r := range result.Results {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

// GetBulkTVShowIDs downloads the TMDB daily TV show export and returns show IDs
// with popularity >= minPopularity. Use minPopularity=0 for all IDs.
func (c *Client) GetBulkTVShowIDs(ctx context.Context, minPopularity float64) ([]int, error) {
	return c.bulkIDs(ctx, "tv_series_ids", func(e tmdbBulkEntry) bool {
		return e.ID > 0 && (minPopularity <= 0 || e.Popularity >= minPopularity)
	})
}
