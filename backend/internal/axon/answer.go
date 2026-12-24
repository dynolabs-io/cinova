package axon

import "strings"

// The answer of a model is not trusted. These make its texts, lists and years fit for a search.

const (
	// MaxText is the length to which a name or a topic is cut.
	MaxText = 80

	maxList = 5
)

// Genres are the names for a genre that a model may use.
const Genres = `Action, Adventure, Animation, Comedy, Crime, Documentary, Drama, Family, Fantasy, History, Horror, Music, Mystery, Romance, Science Fiction, Thriller, War, Western`

// Text puts a text on one line and cuts it.
func Text(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max]))
	}
	return s
}

// Texts drops empty entries: every text contains the empty text, so one would match all titles.
func Texts(ss []string) []string {
	var out []string
	for _, s := range ss {
		if s = Text(s, MaxText); s != "" && len(out) < maxList {
			out = append(out, s)
		}
	}
	return out
}

// Years returns the first and the last year of a search, 0 where there is no limit. A year in
// which no film can be is no limit. 95 is 1995, but 20 could be 1920 or 2020 and is no limit.
func Years(first, last int) (int, int) {
	year := func(y int) int {
		if y >= 30 && y < 100 {
			y += 1900
		}
		if y < 1870 || y > 2100 {
			return 0
		}
		return y
	}
	first, last = year(first), year(last)
	if last > 0 && first > last {
		first, last = last, first
	}
	return first, last
}
