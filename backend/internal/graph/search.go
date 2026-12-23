package graph

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	neo4j "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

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

// searchCypher is one fixed text. Everything that a user or a model wrote reaches the
// database as a parameter, never as part of the query.
var searchCypher = `
	MATCH (n)
	WHERE (n:Movie OR n:TVShow)
	  AND ($media_type = '' OR ($media_type = 'movie' AND n:Movie) OR ($media_type = 'tv' AND n:TVShow))
	  AND ($title = '' OR ` + foldCypher("coalesce(n.title, n.name, '')") + ` CONTAINS $title)
	  AND ($min_date = '' OR coalesce(n.release_date, n.first_air_date, '') >= $min_date)
	  AND ($max_date = '' OR (coalesce(n.release_date, n.first_air_date, '') <> ''
	                          AND coalesce(n.release_date, n.first_air_date) <= $max_date))
	  AND ($min_rating = 0 OR n.vote_average >= $min_rating)
	  AND ($max_runtime = 0 OR (n.runtime > 0 AND n.runtime <= $max_runtime))
	  AND all(names IN $genres WHERE EXISTS {
	        MATCH (n)-[:IN_GENRE]->(g:Genre) WHERE any(x IN names WHERE toLower(g.name) CONTAINS x) })
	  AND all(person IN $people WHERE EXISTS {
	        MATCH (n)<-[:ACTED_IN|DIRECTED|CREATED]-(p:Person) WHERE ` + foldCypher("p.name") + ` CONTAINS person })
	  AND (size($providers) = 0 OR EXISTS {
	        MATCH (n)-[:AVAILABLE_ON {country: $country}]->(v:Provider)
	        WHERE any(x IN $providers WHERE ` + providerKeyCypher("v.provider_name") + ` CONTAINS x) })
	  AND (size($topics) = 0
	       OR any(x IN $topics WHERE coalesce(n.title, n.name, '') =~ x OR coalesce(n.overview, '') =~ x)
	       OR EXISTS { MATCH (n)-[:HAS_THEME|HAS_MOOD]->(t) WHERE any(x IN $topics WHERE t.name =~ x) })
	WITH n ORDER BY coalesce(n.cinova_score, 0) DESC, coalesce(n.popularity, 0) DESC, n.tmdb_id LIMIT $limit
	OPTIONAL MATCH (n)-[:IN_GENRE]->(g:Genre)
	WITH n, collect(DISTINCT {id: g.id, name: g.name}) AS genres
	OPTIONAL MATCH (n)-[avail:AVAILABLE_ON {country: $country}]->(prov:Provider)
	WITH n, genres, collect(DISTINCT {provider_id: prov.provider_id,
	                                  provider_name: prov.provider_name,
	                                  logo_path: prov.logo_path,
	                                  type: avail.type}) AS providers
	RETURN n, genres, providers
	ORDER BY coalesce(n.cinova_score, 0) DESC, coalesce(n.popularity, 0) DESC, n.tmdb_id
`

// SearchTitles returns the films and shows that match the filter, best score first.
func (r *MovieRepository) SearchTitles(ctx context.Context, f SearchFilter, country string, limit int) ([]models.SearchResult, error) {
	genres := make([][]string, len(f.Genres))
	for i, names := range f.Genres {
		genres[i] = lowerAll(names)
	}
	title, people := fold(f.Title), foldAll(f.People)
	providers, topics := providerKeys(f.Providers), topicPatterns(f.Topics)
	if (f.Title != "" && title == "") || len(people) < len(f.People) ||
		(len(f.Providers) > 0 && len(providers) == 0) || (len(f.Topics) > 0 && len(topics) == 0) {
		return []models.SearchResult{}, nil // asked for something without a letter: not the same as no filter
	}
	params := map[string]interface{}{
		"media_type":  f.MediaType,
		"title":       title,
		"genres":      genres,
		"topics":      topics,
		"people":      people,
		"providers":   providers,
		"min_date":    "",
		"max_date":    "",
		"min_rating":  f.MinRating,
		"max_runtime": f.MaxRuntime,
		"country":     country,
		"limit":       limit,
	}
	if f.MinYear > 0 {
		params["min_date"] = fmt.Sprintf("%04d-01-01", f.MinYear)
	}
	if f.MaxYear > 0 {
		params["max_date"] = fmt.Sprintf("%04d-12-31", f.MaxYear)
	}

	records, err := r.driver.RunQuery(ctx, searchCypher, params)
	if err != nil {
		return nil, fmt.Errorf("SearchTitles: %w", err)
	}

	results := make([]models.SearchResult, 0, len(records))
	for _, rec := range records {
		value, _ := rec.Get("n")
		node, ok := value.(neo4j.Node)
		if !ok {
			continue
		}
		mediaType, title, date := "movie", node.Props["title"], strVal(node.Props["release_date"])
		for _, label := range node.Labels {
			if label == "TVShow" {
				mediaType, title, date = "tv", node.Props["name"], strVal(node.Props["first_air_date"])
			}
		}
		res := models.SearchResult{
			TMDBID:      int64Val(node.Props["tmdb_id"]),
			MediaType:   mediaType,
			Title:       strVal(title),
			PosterPath:  strVal(node.Props["poster_path"]),
			VoteAverage: float64Val(node.Props["vote_average"]),
			CinovaScore: float64Val(node.Props["cinova_score"]),
			Overview:    strVal(node.Props["overview"]),
		}
		if len(date) >= 4 {
			res.ReleaseYear = date[:4]
		}
		if v, ok := rec.Get("genres"); ok {
			res.Genres = toGenres(v)
		}
		if v, ok := rec.Get("providers"); ok {
			res.Providers = toProviders(v)
		}
		results = append(results, res)
	}
	return results, nil
}

// topicPatterns finds topics at the start of a word, so "robot" finds "robots" but "rain"
// does not find "train". A topic of up to three letters must be a whole word: "ai" is not
// in "aim". "coming of age" also finds "coming-of-age". The topic itself is quoted, it is
// never read as a pattern.
func topicPatterns(topics []string) []string {
	return mapNonEmpty(topics, func(t string) string {
		words := strings.FieldsFunc(t, func(r rune) bool { return r == '-' || unicode.IsSpace(r) })
		if len(words) == 0 {
			return ""
		}
		for i, w := range words {
			words[i] = strings.NewReplacer("'", `['’]`, "’", `['’]`).Replace(regexp.QuoteMeta(w))
		}
		end := ""
		if utf8.RuneCountInString(t) <= 3 {
			end = `(?![\p{L}\p{N}])`
		}
		return `(?isu).*(?<![\p{L}\p{N}])` + strings.Join(words, `[\s-]+`) + end + `.*`
	})
}

func lowerAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strings.ToLower(s)
	}
	return out
}
