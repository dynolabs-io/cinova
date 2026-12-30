package graph

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// Repository reads and writes the films, the shows and what people did with them.
type Repository struct {
	pool *pgxpool.Pool
}

// NewRepository creates a Repository on the pool of the store.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// What a title is linked to by x. The other table is always n.
const (
	genresOfTitle    = `title_genres x JOIN genres n ON n.id = x.genre_id`
	tagsOfTitle      = `title_tags x JOIN tags n ON n.id = x.tag_id`
	themesOfTitle    = tagsOfTitle + ` AND n.kind = 'theme'`
	moodsOfTitle     = tagsOfTitle + ` AND n.kind = 'mood'`
	peopleOfTitle    = `title_people x JOIN people n ON n.tmdb_id = x.person_id`
	providersOfTitle = `title_providers x JOIN providers n ON n.provider_id = x.provider_id AND x.country = $1`
)

// NoPlot stands in place of the plot of a film for which Wikipedia has none, so that the job which
// asks for the plots leaves it out. It is no text for anybody: queries read plotOfTitle.
const NoPlot = "__no_plot__"

// The pieces that several queries share. In all of them t is a row of titles, and $1 is the
// country where one is needed.
const (
	plotOfTitle = `CASE t.plot_summary WHEN '` + NoPlot + `' THEN '' ELSE t.plot_summary END`

	// movieColumns are what movieFields reads, in the same order.
	movieColumns = `t.media_type, t.tmdb_id, t.imdb_id, t.wikidata_id, t.title, t.original_title,
		t.tagline, t.overview, t.released, t.runtime, t.vote_average, t.vote_count, t.popularity,
		t.budget, t.revenue, t.certification, t.trailer_youtube_key, t.poster_path, t.backdrop_path,
		t.original_language, t.spoken_languages, t.collection_id, t.collection_name, t.adult,
		t.cinova_score, t.imdb_score, t.rt_score, t.metacritic_score,
		` + plotOfTitle + `, t.cinova_synopsis, t.cinova_editorial,
		CASE t.vertical_trailer_youtube_key WHEN 'NOT_FOUND' THEN '' ELSE t.vertical_trailer_youtube_key END,
		t.source, t.overview_url`

	// showColumns are what showFields reads, in the same order.
	showColumns = `t.media_type, t.tmdb_id, t.wikidata_id, t.title, t.original_title,
		t.tagline, t.overview, t.released, t.last_air_date, t.number_of_seasons, t.number_of_episodes,
		t.vote_average, t.vote_count, t.popularity, t.poster_path, t.backdrop_path,
		t.original_language, t.status, t.cinova_score, t.trailer_youtube_key,
		t.plot_summary, t.cinova_synopsis, t.cinova_editorial, t.source, t.overview_url`

	// titleGenres is a []models.Genre.
	titleGenres = `(
		SELECT jsonb_agg(jsonb_build_object('id', n.id, 'name', n.name) ORDER BY n.name, n.id)
		FROM ` + genresOfTitle + `
		WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id)`

	// offerOrder sorts the offers x of one provider, the best for a person first.
	offerOrder = `array_position(ARRAY['flatrate', 'free', 'ads', 'rent', 'buy'], x.type)`

	// providerList begins a query that makes one []models.Provider of its rows.
	providerList = `
		SELECT jsonb_agg(jsonb_build_object('provider_id', n.provider_id, 'provider_name', n.name,
		                                    'logo_path', n.logo_path, 'type', x.type)
		                 ORDER BY n.display_priority, n.provider_id, ` + offerOrder + `)`

	// titleProviders is a []models.Provider: those in the country $1.
	titleProviders = `(` + providerList + `
		FROM ` + providersOfTitle + `
		WHERE x.media_type = t.media_type AND x.tmdb_id = t.tmdb_id)`

	// A list query first chooses its page and then reads the details of these titles only:
	//
	//	WITH page AS (SELECT t.media_type, t.tmdb_id, row_number() OVER (ORDER BY ...) AS place
	//	              FROM titles t WHERE ... ORDER BY place LIMIT ...) + pageTail
	//
	// A query that needs more per title puts it between pageColumns and pageJoin.
	pageColumns = ` SELECT ` + movieColumns + `, ` + titleGenres + `, ` + titleProviders
	pageJoin    = ` FROM page JOIN titles t USING (media_type, tmdb_id) ORDER BY page.place`
	pageTail    = pageColumns + pageJoin

	// available is the condition that a title is offered in any way in the country $1, or that nobody
	// knows whether it is. For many titles PostgreSQL reads all offers of the country at once.
	// availableEach is the same for a list that ends after a few: OFFSET 0 makes it ask title by title.
	available     = `(t.source = 'open' OR EXISTS (` + offersOfTitle + `))`
	availableEach = `(t.source = 'open' OR EXISTS (` + offersOfTitle + ` OFFSET 0))`
	offersOfTitle = `
		SELECT 1 FROM title_providers a
		WHERE a.media_type = t.media_type AND a.tmdb_id = t.tmdb_id AND a.country = $1`

	// agedScore ranks by quality with the age bias used across Discover and Home (lambda = 0.15
	// per year). Titles without a usable date count as 2000. A year far in the future is a mistake
	// in the data, and exp would fail on it, and with it the whole list.
	agedScore = `(t.cinova_score * exp(-0.15 * (extract(year FROM now() AT TIME ZONE 'UTC')::float8
		- CASE WHEN t.released ~ '^[0-9]{4}' THEN least(left(t.released, 4)::int, 2100) ELSE 2000 END)))`
)

// movieFields are the places for movieColumns. A column that a query adds is one more place.
func movieFields(m *models.Movie) []any {
	return []any{
		&m.MediaType, &m.TMDBID, &m.IMDbID, &m.WikidataID, &m.Title, &m.OriginalTitle,
		&m.Tagline, &m.Overview, &m.ReleaseDate, &m.Runtime, &m.VoteAverage, &m.VoteCount, &m.Popularity,
		&m.Budget, &m.Revenue, &m.Certification, &m.TrailerYouTubeKey, &m.PosterPath, &m.BackdropPath,
		&m.OriginalLanguage, &m.SpokenLanguages, &m.CollectionID, &m.CollectionName, &m.Adult,
		&m.CinovaScore, &m.IMDbScore, &m.RTScore, &m.MetacriticScore,
		&m.PlotSummary, &m.CinovaSynopsis, &m.CinovaEditorial,
		&m.VerticalTrailerYouTubeKey, &m.Source, &m.OverviewURL,
	}
}

// showFields are the places for showColumns.
func showFields(s *models.TVShow) []any {
	return []any{
		&s.MediaType, &s.TMDBID, &s.WikidataID, &s.Name, &s.OriginalName,
		&s.Tagline, &s.Overview, &s.FirstAirDate, &s.LastAirDate, &s.NumberOfSeasons, &s.NumberOfEpisodes,
		&s.VoteAverage, &s.VoteCount, &s.Popularity, &s.PosterPath, &s.BackdropPath,
		&s.OriginalLanguage, &s.Status, &s.CinovaScore, &s.TrailerYouTubeKey,
		&s.PlotSummary, &s.CinovaSynopsis, &s.CinovaEditorial, &s.Source, &s.OverviewURL,
	}
}

// pageFields are the places for pageColumns.
func pageFields(m *models.Movie) []any {
	return append(movieFields(m), &m.Genres, &m.Providers)
}

// collect reads all rows of a query, also its error. fields tells where the columns of a row go.
func collect[T any](rows pgx.Rows, fields func(*T) []any) ([]T, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (v T, err error) {
		err = row.Scan(fields(&v)...)
		return v, err
	})
}

// queryMovies runs a list query that ends in pageTail.
func (r *Repository) queryMovies(ctx context.Context, sql string, args ...any) ([]models.Movie, error) {
	rows, _ := r.pool.Query(ctx, sql, args...)
	return collect(rows, pageFields)
}

// checkMediaType returns an error for everything but "movie" and "tv". A statement that selects
// from titles would find nothing for it, and nobody would notice.
func checkMediaType(mediaType string) error {
	if mediaType != "movie" && mediaType != "tv" {
		return fmt.Errorf("unknown media type %q", mediaType)
	}
	return nil
}
