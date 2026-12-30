package wikidata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// The ordinary API gives many items in one answer. The query service, which the rest of this
// package asks, is made for questions and not for reading thousands of titles.
const (
	MaxItems    = 50 // in one question to Wikidata
	MaxArticles = 20 // in one question to Wikipedia
)

// The numbers of the critics among the items of Wikidata.
const (
	rottenTomatoes = "Q105584"
	metacritic     = "Q150248"
	imdb           = "Q37312"
)

// Item is what Wikidata knows about something: a film, a person, a genre.
type Item struct {
	ID        string
	Labels    group[struct{ Value string }]
	Sitelinks group[struct{ Title string }]
	Claims    group[[]Claim]
}

// group is a map in the answers of Wikidata, which writes an empty one as [].
type group[T any] map[string]T

func (g *group[T]) UnmarshalJSON(data []byte) error {
	if string(data) == "[]" {
		return nil
	}
	return json.Unmarshal(data, (*map[string]T)(g))
}

// Claim is one thing that an item says about a property.
type Claim struct {
	Value      `json:"mainsnak"`
	Rank       string
	Qualifiers group[[]Value]
}

// Value is one value of Wikidata. Each method reads one kind and returns nothing for another.
type Value struct {
	Data struct{ Value json.RawMessage } `json:"datavalue"`
}

// Text reads a plain text, for example a number in another catalogue.
func (v Value) Text() (text string) {
	_ = json.Unmarshal(v.Data.Value, &text)
	return text
}

// Item reads the number of another item, for example of a person.
func (v Value) Item() string {
	var item struct{ ID string }
	_ = json.Unmarshal(v.Data.Value, &item)
	return item.ID
}

// Title reads a text with its language.
func (v Value) Title() (text, language string) {
	var title struct{ Text, Language string }
	_ = json.Unmarshal(v.Data.Value, &title)
	return title.Text, title.Language
}

// Amount reads a quantity and the item of its unit.
func (v Value) Amount() (amount float64, unit string) {
	var quantity struct{ Amount, Unit string }
	_ = json.Unmarshal(v.Data.Value, &quantity)
	amount, _ = strconv.ParseFloat(quantity.Amount, 64)
	return amount, quantity.Unit[strings.LastIndex(quantity.Unit, "/")+1:]
}

// Date reads a date as exactly as it is known: YYYY-MM-DD, YYYY-MM or YYYY.
func (v Value) Date() string {
	var date struct {
		Time      string
		Precision int
	}
	_ = json.Unmarshal(v.Data.Value, &date)
	day, ok := strings.CutPrefix(date.Time, "+")
	length := map[int]int{11: 10, 10: 7, 9: 4}[date.Precision]
	if !ok || len(day) < 10 {
		return ""
	}
	return day[:length]
}

// Qualifier returns the first value that a claim has for a property.
func (c Claim) Qualifier(property string) Value {
	for _, v := range c.Qualifiers[property] {
		return v
	}
	return Value{}
}

// All returns what an item says about a property, the preferred first, without what is marked as
// wrong.
func (i Item) All(property string) []Claim {
	var preferred, others []Claim
	for _, c := range i.Claims[property] {
		switch c.Rank {
		case "deprecated":
		case "preferred":
			preferred = append(preferred, c)
		default:
			others = append(others, c)
		}
	}
	return append(preferred, others...)
}

// Items returns the items that an item names in a property, each once.
func (i Item) Items(property string) []string {
	var ids []string
	for _, c := range i.All(property) {
		if id := c.Item(); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Text returns the first text of a property.
func (i Item) Text(property string) string {
	for _, c := range i.All(property) {
		if text := c.Text(); text != "" {
			return text
		}
	}
	return ""
}

// Name returns the English name, or the one that holds for all languages.
func (i Item) Name() string {
	if name := i.Labels["en"].Value; name != "" {
		return name
	}
	return i.Labels["mul"].Value
}

// Critics returns the review scores of a title, as GetMovieEnrichment does: the newest of each.
func (i Item) Critics() *MovieEnrichment {
	found := &MovieEnrichment{RTScore: -1, MetaScore: -1, IMDbScore: -1}
	newest := map[*float64]string{}
	for _, c := range i.All("P444") {
		var score float64
		var ok bool
		var place *float64
		switch c.Qualifier("P447").Item() {
		case rottenTomatoes:
			score, ok = parseRTScore(c.Text())
			place = &found.RTScore
		case metacritic:
			score, ok = parseMetacriticScore(c.Text())
			place = &found.MetaScore
		case imdb:
			score, ok = parseIMDbScore(c.Text())
			place = &found.IMDbScore
		}
		date := c.Qualifier("P585").Date()
		if ok && (*place < 0 || date > newest[place]) {
			*place, newest[place] = score, date
		}
	}
	return found
}

// FindItems returns the IDs of the items that have one of the numbers in a property, for example
// P4947, the number of a film at TMDB. It takes up to MaxItems numbers.
func (c *Client) FindItems(ctx context.Context, property string, numbers []int) ([]string, error) {
	any := make([]string, len(numbers))
	for i, n := range numbers {
		any[i] = property + "=" + strconv.Itoa(n)
	}
	var found struct{ Search []struct{ Title string } }
	err := c.askWiki(ctx, "www.wikidata.org", url.Values{
		"action": {"query"}, "list": {"search"}, "srprop": {""}, "srlimit": {"100"},
		"srsearch": {"haswbstatement:" + strings.Join(any, "|")},
	}, "query", &found)
	if err != nil {
		return nil, fmt.Errorf("items with %s: %w", property, err)
	}
	ids := make([]string, len(found.Search))
	for i, hit := range found.Search {
		ids[i] = hit.Title
	}
	return ids, nil
}

// GetItems returns up to MaxItems items by their IDs. Without claims it is a short answer with
// their names.
func (c *Client) GetItems(ctx context.Context, ids []string, claims bool) (map[string]Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	props := "labels"
	if claims {
		props = "labels|claims|sitelinks"
	}
	var items map[string]Item
	err := c.askWiki(ctx, "www.wikidata.org", url.Values{
		"action": {"wbgetentities"}, "ids": {strings.Join(ids, "|")}, "props": {props},
		"languages": {"en|mul"}, "sitefilter": {"enwiki"},
	}, "entities", &items)
	if err != nil {
		return nil, fmt.Errorf("%d items: %w", len(ids), err)
	}
	if len(items) == 0 { // one ID that is none, and Wikidata tells nothing about the others too
		return nil, fmt.Errorf("Wikidata knows none of %d items, from %s to %s", len(ids), ids[0], ids[len(ids)-1])
	}
	return items, nil
}

// GetIntroductions returns how up to MaxArticles articles of the English Wikipedia begin, as plain
// text, by the titles that were asked for.
func (c *Client) GetIntroductions(ctx context.Context, titles []string) (map[string]string, error) {
	if len(titles) == 0 {
		return nil, nil
	}
	type renamed []struct{ From, To string }
	var answer struct {
		Normalized, Redirects renamed
		Pages                 group[struct{ Title, Extract string }]
	}
	err := c.askWiki(ctx, "en.wikipedia.org", url.Values{
		"action": {"query"}, "prop": {"extracts"}, "exintro": {"1"}, "explaintext": {"1"},
		"exlimit": {strconv.Itoa(MaxArticles)}, "redirects": {"1"}, "titles": {strings.Join(titles, "|")},
	}, "query", &answer)
	if err != nil {
		return nil, fmt.Errorf("introductions of %d articles: %w", len(titles), err)
	}
	texts := map[string]string{}
	for _, page := range answer.Pages {
		texts[page.Title] = page.Extract
	}
	found := map[string]string{}
	for _, asked := range titles {
		title := asked
		for _, names := range []renamed{answer.Normalized, answer.Redirects} {
			for _, n := range names {
				if n.From == title {
					title = n.To
					break
				}
			}
		}
		if text := strings.TrimSpace(texts[title]); text != "" {
			found[asked] = text
		}
	}
	return found, nil
}
