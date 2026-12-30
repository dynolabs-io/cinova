package opendata

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

// genre is a genre of TMDB, by which the app and the search know the titles, and the words by which
// one of Wikidata or TVmaze belongs to it. They have hundreds of finer ones.
type genre struct {
	id    int64
	name  string
	words []string
}

var filmGenres = []genre{
	{28, "Action", []string{"action", "martial art", "superhero"}},
	{12, "Adventure", []string{"adventure", "swashbuckler"}},
	{16, "Animation", []string{"animat", "anime", "cartoon"}},
	{35, "Comedy", []string{"comedy", "comedic", "parody", "satir"}},
	{80, "Crime", []string{"crime", "gangster", "heist", "mafia", "police", "noir"}},
	{99, "Documentary", []string{"documentary"}},
	{18, "Drama", []string{"drama"}},
	{10751, "Family", []string{"family film", "children"}},
	{14, "Fantasy", []string{"fantasy", "fairy tale"}},
	{36, "History", []string{"histor", "period"}},
	{27, "Horror", []string{"horror", "slasher", "zombie"}},
	{10402, "Music", []string{"music", "concert"}},
	{9648, "Mystery", []string{"mystery", "detective", "whodunit"}},
	{10749, "Romance", []string{"romance", "romantic"}},
	{878, "Science Fiction", []string{"science fiction", "science-fiction", "cyberpunk", "dystop"}},
	{10770, "TV Movie", []string{"television film"}},
	{53, "Thriller", []string{"thriller"}},
	{10752, "War", []string{"war film", "anti-war", "war drama"}},
	{37, "Western", []string{"western"}},
}

var showGenres = []genre{
	{10759, "Action & Adventure", []string{"action", "adventure", "superhero"}},
	{16, "Animation", []string{"animat", "anime", "cartoon"}},
	{35, "Comedy", []string{"comedy", "sitcom"}},
	{80, "Crime", []string{"crime"}},
	{99, "Documentary", []string{"documentary", "nature"}},
	{18, "Drama", []string{"drama", "medical", "legal"}},
	{10751, "Family", []string{"family"}},
	{10762, "Kids", []string{"children"}},
	{9648, "Mystery", []string{"mystery", "horror", "thriller"}},
	{10763, "News", []string{"news"}},
	{10764, "Reality", []string{"reality", "game show"}},
	{10765, "Sci-Fi & Fantasy", []string{"science fiction", "science-fiction", "fantasy", "supernatural"}},
	{10766, "Soap", []string{"soap"}},
	{10767, "Talk", []string{"talk show"}},
	{10768, "War & Politics", []string{"war", "politic"}},
	{37, "Western", []string{"western"}},
}

// genres returns the genres of TMDB to which the names belong.
func genres(names []string, all []genre) []models.Genre {
	var found []models.Genre
	for _, g := range all {
		if slices.ContainsFunc(names, func(name string) bool { return belongs(name, g) }) {
			found = append(found, models.Genre{ID: g.id, Name: g.name})
		}
	}
	return found
}

func belongs(name string, g genre) bool {
	name = strings.ToLower(name)
	return slices.ContainsFunc(g.words, func(word string) bool { return strings.Contains(name, word) })
}

const (
	maxSubjects = 6
	maxThemes   = 8
)

// themes returns what a title is about, first by its subjects and then by its finer genres: a heist,
// a superhero. A genre that TMDB has too is no theme.
func themes(subjects, kinds []string, known []genre) []models.Theme {
	var found []models.Theme
	add := func(name string, score float64) {
		name = heading(name)
		same := func(t models.Theme) bool { return strings.EqualFold(t.Name, name) }
		if name != "" && len(found) < maxThemes && !slices.ContainsFunc(found, same) {
			found = append(found, models.Theme{Name: name, Score: score})
		}
	}
	for _, name := range first(subjects, maxSubjects) {
		add(name, 0.9)
	}
	for _, name := range kinds {
		for _, end := range []string{" anime and manga", " television series", " television program", " film", " series", "'s"} {
			name = strings.TrimSuffix(name, end)
		}
		plain := func(g genre) bool {
			return strings.EqualFold(name, g.name) || slices.Contains(g.words, strings.ToLower(name))
		}
		if strings.Contains(name, "based on") || strings.EqualFold(name, "television") || strings.EqualFold(name, "film") ||
			slices.ContainsFunc(known, plain) || slices.ContainsFunc(filmGenres, plain) {
			continue
		}
		add(name, 0.6)
	}
	return found
}

// heading writes a name as the themes of the model are written: "Artificial Intelligence".
func heading(name string) string {
	words := strings.Fields(name)
	for i, word := range words {
		if i > 0 && slices.Contains([]string{"a", "an", "and", "at", "by", "for", "from", "in", "of", "on", "or", "the", "to", "with"}, word) {
			continue
		}
		letters := []rune(word)
		letters[0] = unicode.ToUpper(letters[0])
		words[i] = string(letters)
	}
	return strings.Join(words, " ")
}

// forAdults tells whether a title is pornography by one of its genres.
func forAdults(genres []string) bool {
	return slices.ContainsFunc(genres, func(name string) bool {
		name = strings.ToLower(name)
		return name == "adult" || strings.Contains(name, "porn") || strings.Contains(name, "hentai") || strings.Contains(name, "softcore")
	})
}

const (
	longestText = 700 // letters
	shortestCut = 200
)

// opening returns the beginning of an article: whole sentences, as many as fit.
func opening(text string) string {
	letters := []rune(strings.Join(strings.Fields(text), " "))
	if len(letters) <= longestText {
		return string(letters)
	}
	cut := string(letters[:longestText])
	if end := strings.LastIndex(cut, ". "); end >= shortestCut {
		return cut[:end+1]
	}
	return cut[:max(strings.LastIndex(cut, " "), 0)] + "…"
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

// plain returns the text of a description in HTML.
func plain(text string) string {
	text = strings.NewReplacer("</p>", " ", "<br>", " ", "<br />", " ", "<br/>", " ").Replace(text)
	return strings.Join(strings.Fields(html.UnescapeString(htmlTag.ReplaceAllString(text, ""))), " ")
}
