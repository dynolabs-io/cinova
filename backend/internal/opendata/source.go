// Package opendata makes films and shows of sources that need no key: Wikidata, Wikipedia, TVmaze and
// YouTube. docs/adr/0006 says why, and what these titles lack.
package opendata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"golang.org/x/time/rate"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/telemetry"
	"github.com/dynolabs-io/cinova/backend/internal/tmdb"
	"github.com/dynolabs-io/cinova/backend/internal/wikidata"
)

const (
	tries       = 5 // that one question gets
	longestWait = 2 * time.Minute
	maxCast     = 12
	photoWidth  = 330 // one of the widths that Wikimedia keeps ready
	posterWidth = 500

	// openSource is what titles.source holds for the titles of this package.
	openSource = "open"
)

// Source reads titles. It asks each host slowly, one question after the other.
type Source struct {
	wiki   *wikidata.Client
	client *http.Client
	limits map[string]*rate.Limiter
	pause  time.Duration // before a question is asked again

	names  map[string]string // of the items that titles name, by their IDs
	things map[string]thing  // the people and languages among them, of which more is needed
}

// thing is a person or a language.
type thing struct {
	name         string
	number       int64  // of a person at TMDB
	photo        string // address
	directs      bool
	influencedBy []string // IDs
	code         string   // of a language
}

// New returns a Source with the pace that suits its hosts.
func New(wiki *wikidata.Client) *Source {
	pace := func(perSecond rate.Limit) *rate.Limiter { return rate.NewLimiter(perSecond, 1) }
	return &Source{
		wiki:   wiki,
		client: &http.Client{Transport: telemetry.Outgoing{}, Timeout: 30 * time.Second},
		limits: map[string]*rate.Limiter{
			"www.wikidata.org": pace(1),
			"en.wikipedia.org": pace(1),
			"api.tvmaze.com":   pace(1.5), // it allows 20 in ten seconds
			"www.youtube.com":  pace(3),
			"i.ytimg.com":      pace(5),
		},
		pause:  5 * time.Second,
		names:  map[string]string{},
		things: map[string]thing{},
	}
}

// ask puts a question to a host, again when it gets no answer. A load has time.
func (s *Source) ask(ctx context.Context, host string, question func() error) error {
	for try := 1; ; try++ {
		if err := s.limits[host].Wait(ctx); err != nil {
			return err
		}
		err := question()
		if err == nil || try == tries {
			return err
		}
		wait := time.Duration(try) * s.pause
		var busy *wikidata.BusyError
		if errors.As(err, &busy) {
			wait = min(max(wait, busy.After), longestWait)
		}
		log.Info().Err(err).Str("host", host).Dur("wait", wait).Msg("open sources: asking again")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// get reads the JSON at an address into out, or with nil only whether something is there. found is
// false when the host does not have it or gives it to nobody.
func (s *Source) get(ctx context.Context, address string, out any) (found bool, err error) {
	u, err := url.Parse(address)
	if err != nil {
		return false, err
	}
	method := http.MethodGet
	if out == nil {
		method = http.MethodHead
	}
	err = s.ask(ctx, u.Host, func() error {
		req, err := http.NewRequestWithContext(ctx, method, address, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", wikidata.UserAgent)
		resp, err := s.client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK:
			if found = true; out == nil {
				return nil
			}
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				return fmt.Errorf("answer of %s: %w", u.Host, err)
			}
			return nil
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			return nil
		case http.StatusTooManyRequests:
			return &wikidata.BusyError{Host: u.Host, After: 2 * s.pause}
		}
		return fmt.Errorf("%s answers with status %d", u.Host, resp.StatusCode)
	})
	return found, err
}

// items returns the items of titles by their TMDB numbers, which Wikidata has in a property. When two
// items have the same number, it is the one that says more.
func (s *Source) items(ctx context.Context, property string, titles []tmdb.Popular) (map[int]wikidata.Item, error) {
	found := map[int]wikidata.Item{}
	numbers := make([]int, len(titles))
	for i, t := range titles {
		numbers[i] = t.ID
	}
	for some := range slices.Chunk(numbers, wikidata.MaxItems) {
		var ids []string
		err := s.ask(ctx, "www.wikidata.org", func() (err error) {
			ids, err = s.wiki.FindItems(ctx, property, some)
			return err
		})
		if err != nil {
			return nil, err
		}
		for some := range slices.Chunk(ids, wikidata.MaxItems) {
			items, err := s.read(ctx, some, true)
			if err != nil {
				return nil, err
			}
			for _, id := range some {
				item := items[id]
				for _, c := range item.All(property) {
					n, err := strconv.Atoi(c.Text())
					if err == nil && slices.Contains(numbers, n) && len(item.Claims) > len(found[n].Claims) {
						found[n] = item
					}
				}
			}
		}
	}
	return found, nil
}

func (s *Source) read(ctx context.Context, ids []string, claims bool) (items map[string]wikidata.Item, err error) {
	err = s.ask(ctx, "www.wikidata.org", func() (err error) {
		items, err = s.wiki.GetItems(ctx, ids, claims)
		return err
	})
	return items, err
}

// learnNames makes the names of items known. An item without an English name gets "".
func (s *Source) learnNames(ctx context.Context, ids []string) error {
	for some := range slices.Chunk(unknown(ids, s.names), wikidata.MaxItems) {
		items, err := s.read(ctx, some, false)
		if err != nil {
			return err
		}
		for _, id := range some {
			s.names[id] = items[id].Name()
		}
	}
	return nil
}

// learnThings makes people and languages known.
func (s *Source) learnThings(ctx context.Context, ids []string) error {
	for some := range slices.Chunk(unknown(ids, s.things), wikidata.MaxItems) {
		items, err := s.read(ctx, some, true)
		if err != nil {
			return err
		}
		for _, id := range some {
			item := items[id]
			number, _ := strconv.ParseInt(item.Text("P4985"), 10, 64)
			s.things[id] = thing{
				name:         item.Name(),
				number:       number,
				photo:        commons(item.Text("P18"), photoWidth),
				directs:      slices.Contains(item.Items("P106"), "Q2526255"),
				influencedBy: item.Items("P737"),
				code:         item.Text("P218"),
			}
		}
	}
	return nil
}

// unknown returns the IDs that are not in known, each once. An empty one stands for no item.
func unknown[T any](ids []string, known map[string]T) []string {
	out, seen := []string{}, map[string]bool{}
	for _, id := range ids {
		if _, ok := known[id]; !ok && !seen[id] && id != "" {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (s *Source) namesOf(ids []string) []string {
	var names []string
	for _, id := range ids {
		if name := s.names[id]; name != "" {
			names = append(names, name)
		}
	}
	return names
}

// people returns those who have a number at TMDB: without one nobody finds them again.
func (s *Source) people(ids []string) []models.Person {
	var people []models.Person
	for i, id := range ids {
		if p := s.things[id]; p.number > 0 && p.name != "" {
			people = append(people, models.Person{TMDBID: p.number, WikidataID: id, Name: p.name, ProfilePath: p.photo, Order: i})
		}
	}
	return people
}

// cast returns the actors with their characters. Wikidata names them in the order of the billing,
// as good as always.
func (s *Source) cast(item wikidata.Item) []models.Person {
	characters := map[string]string{}
	for _, c := range item.All("P161") {
		name := s.names[c.Qualifier("P453").Item()]
		if name == "" {
			name = c.Qualifier("P4633").Text()
		}
		if characters[c.Item()] == "" {
			characters[c.Item()] = name
		}
	}
	people := s.people(first(item.Items("P161"), maxCast))
	for i := range people {
		people[i].Role = characters[people[i].WikidataID]
	}
	return people
}

// originalTitle returns the title in the language in which a film or show was made, and that language.
func (s *Source) originalTitle(item wikidata.Item) (title, language string) {
	for _, c := range item.All("P1476") {
		if title, language = c.Title(); title != "" {
			break
		}
	}
	for _, id := range item.Items("P364") {
		if code := s.things[id].code; code != "" {
			return title, code
		}
	}
	if len(language) != 2 { // for example mul
		language = ""
	}
	return title, language
}

// introductions returns how the articles of the items begin, by the IDs of the items.
func (s *Source) introductions(ctx context.Context, items map[int]wikidata.Item) (map[string]string, error) {
	ids := map[string]string{}
	var titles []string
	for _, item := range items {
		if title := item.Sitelinks["enwiki"].Title; title != "" {
			ids[title] = item.ID
			titles = append(titles, title)
		}
	}
	slices.Sort(titles)
	texts := map[string]string{}
	for some := range slices.Chunk(titles, wikidata.MaxArticles) {
		var found map[string]string
		err := s.ask(ctx, "en.wikipedia.org", func() (err error) {
			found, err = s.wiki.GetIntroductions(ctx, some)
			return err
		})
		if err != nil {
			return nil, err
		}
		for title, text := range found {
			texts[ids[title]] = opening(text)
		}
	}
	return texts, nil
}

func articleURL(item wikidata.Item) string {
	return "https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(item.Sitelinks["enwiki"].Title, " ", "_"))
}

// commons returns the address of a picture at Wikimedia Commons. The page about it, with its author
// and licence, is File:<name> there.
func commons(file string, width int) string {
	if file == "" {
		return ""
	}
	return fmt.Sprintf("https://commons.wikimedia.org/wiki/Special:FilePath/%s?width=%d",
		url.PathEscape(strings.ReplaceAll(file, " ", "_")), width)
}

func first[T any](list []T, n int) []T { return list[:min(n, len(list))] }
