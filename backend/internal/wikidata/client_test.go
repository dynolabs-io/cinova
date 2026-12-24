package wikidata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

type answers func(*http.Request) (string, error)

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := a(r)
	if err != nil {
		return nil, err
	}
	status, err := strconv.Atoi(body)
	if err != nil {
		status = http.StatusOK
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// tooMany refuses every question, with this text in the header Retry-After.
type tooMany string

func (after tooMany) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {string(after)}}, Body: http.NoBody, Request: r}, nil
}

func TestWhenToAskAgain(t *testing.T) {
	date := func(in time.Duration) string { return time.Now().Add(in).UTC().Format(http.TimeFormat) }
	for after, want := range map[string]time.Duration{
		"12":             12 * time.Second,
		"0":              0,
		date(time.Hour):  time.Hour,
		date(-time.Hour): 0,
		"":               5 * time.Second,
		"-1":             5 * time.Second,
		"soon":           5 * time.Second,
	} {
		client := NewClient()
		client.httpClient.Transport = tooMany(after)
		_, err := client.GetWikipediaPlot(context.Background(), "Q1")
		var busy *BusyError
		if !errors.As(err, &busy) || busy.Host != "www.wikidata.org" || (busy.After-want).Abs() > 2*time.Second {
			t.Errorf("%q: %v, want %s", after, err, want)
		}
	}
}

// Without one of the three answers a load must not take the others for all that Wikidata knows.
func TestGetMovieEnrichment(t *testing.T) {
	const nothing = `{"results":{"bindings":[]}}`
	known := map[string]string{
		"P444":  `{"results":{"bindings":[{"score":{"value":"87%"},"reviewerLabel":{"value":"Rotten Tomatoes"}}]}}`,
		"P166":  `{"results":{"bindings":[{"award":{"type":"uri","value":"http://www.wikidata.org/entity/Q102427"},"awardLabel":{"value":"Best Picture"}}]}}`,
		"P1411": `{"results":{"bindings":[{"award":{"type":"uri","value":"http://www.wikidata.org/entity/Q103360"},"awardLabel":{"value":"Best Director"}}]}}`,
	}
	ask := func(answer func(property string) string) (*MovieEnrichment, error) {
		client := NewClient()
		client.httpClient.Transport = answers(func(r *http.Request) (string, error) {
			for property := range known {
				if strings.Contains(r.URL.Query().Get("query"), "p:"+property+" ") {
					if body := answer(property); body != "" {
						return body, nil
					}
					return "", context.DeadlineExceeded
				}
			}
			return "", errors.New("another question")
		})
		return client.GetMovieEnrichment(context.Background(), "Q1")
	}

	film, err := ask(func(property string) string { return known[property] })
	if err != nil || film.RTScore != 0.87 || film.MetaScore != -1 || len(film.Awards) != 2 || film.Awards[0].IsNomination || !film.Awards[1].IsNomination {
		t.Errorf("a known film: %+v, %v", film, err)
	}
	film, err = ask(func(string) string { return nothing })
	if err != nil || film.RTScore != -1 || film.MetaScore != -1 || film.IMDbScore != -1 || len(film.Awards) != 0 {
		t.Errorf("an unknown film: %+v, %v", film, err)
	}
	for property, c := range map[string]struct {
		what   string
		score  float64 // what came before
		awards int
	}{"P444": {"review scores of Q1", -1, 0}, "P166": {"awards of Q1", 0.87, 0}, "P1411": {"nominations of Q1", 0.87, 1}} {
		for answer, failure := range map[string]string{
			"":            "deadline exceeded",
			"503":         "status 503",
			"429":         "status 429",
			`{"results":`: "unexpected EOF",
			`{}`:          "without bindings",
		} {
			film, err := ask(func(p string) string {
				if p == property {
					return answer
				}
				return known[p]
			})
			if text := fmt.Sprint(err); !strings.HasPrefix(text, c.what) || !strings.Contains(text, failure) || strings.Contains(text, "query=") {
				t.Errorf("%s with %q: %v", c.what, answer, err)
			}
			if film.RTScore != c.score || len(film.Awards) != c.awards {
				t.Errorf("%s with %q: %+v", c.what, answer, film)
			}
		}
	}

	client := NewClient()
	client.httpClient.Transport = tooMany("12")
	_, err = client.GetMovieEnrichment(context.Background(), "Q1")
	var busy *BusyError
	if !errors.As(err, &busy) || *busy != (BusyError{"query.wikidata.org", 12 * time.Second}) {
		t.Errorf("too many questions: %v", err)
	}
}

func TestGetWikipediaPlot(t *testing.T) {
	const (
		item     = `{"entities":{"Q1":{"sitelinks":{"dewiki":{"title":"Heat"},"enwiki":{"title":"Heat"}}}}}`
		sections = `{"parse":{"sections":[{"index":"1","line":"Cast"},{"index":"2","line":"Plot"}]}}`
		text     = `{"parse":{"wikitext":{"*":"Section NUMBER of [[HOST]]"}}}`
		gone     = `{"error":{"code":"missingtitle","info":"The page you specified doesn't exist."}}`
		busy     = `{"error":{"code":"maxlag","info":"Waiting for a server"}}`
		slow     = "" // no answer in time
	)
	for name, c := range map[string]struct {
		item, sections, text string // an answer, or the number of a status
		plot, failure        string
	}{
		"a plot":                    {item, sections, text, "Section 2 of en.wikipedia.org", ""},
		"only an introduction":      {item, `{"parse":{"sections":[]}}`, text, "Section 0 of en.wikipedia.org", ""},
		"in one other language":     {`{"entities":{"Q1":{"sitelinks":{"zh_yuewiki":{"title":"Heat"}}}}}`, sections, text, "Section 2 of zh-yue.wikipedia.org", ""},
		"unknown item":              {`{"error":{"code":"no-such-entity","info":"Could not find it"}}`, slow, slow, "", ""},
		"no article":                {`{"entities":{"Q1":{"sitelinks":{}}}}`, slow, slow, "", ""},
		"only pictures":             {`{"entities":{"Q1":{"sitelinks":{"commonswiki":{"title":"Category:Heat"}}}}}`, slow, slow, "", ""},
		"the article is gone":       {item, gone, gone, "", ""},
		"the section is gone":       {item, sections, `{"error":{"code":"nosuchsection","info":"There is no section 2."}}`, "", ""},
		"the text is empty":         {item, sections, `{"parse":{"wikitext":{"*":"{{Infobox}}"}}}`, "", ""},
		"Wikidata is slow":          {slow, sections, text, "", "deadline"},
		"Wikidata has too much":     {"429", sections, text, "", "429"},
		"Wikidata is busy":          {busy, sections, text, "", "Waiting for a server"},
		"Wikidata says nothing":     {`{}`, sections, text, "", "without entities"},
		"an error page":             {"<html>", sections, text, "", "answer of www.wikidata.org"},
		"Wikipedia is slow":         {item, slow, text, "", "deadline"},
		"Wikipedia is down":         {item, "503", text, "", "503"},
		"Wikipedia is busy":         {item, busy, text, "", "Waiting for a server"},
		"Wikipedia is slow later":   {item, sections, slow, "", "deadline"},
		"Wikipedia is down later":   {item, sections, "503", "", "503"},
		"Wikipedia is busy later":   {item, sections, busy, "", "Waiting for a server"},
		"Wikipedia breaks off then": {item, sections, `{"parse":`, "", "unexpected EOF"},
	} {
		client := NewClient()
		client.httpClient.Transport = answers(func(r *http.Request) (string, error) {
			q := r.URL.Query()
			body := c.text
			switch {
			case r.URL.Host == "www.wikidata.org":
				body = c.item
			case q.Get("prop") == "sections":
				body = c.sections
			}
			if body == slow {
				return "", context.DeadlineExceeded
			}
			return strings.NewReplacer("NUMBER", q.Get("section"), "HOST", r.URL.Host).Replace(body), nil
		})
		plot, err := client.GetWikipediaPlot(context.Background(), "Q1")
		if plot != c.plot || (err != nil) != (c.failure != "") || err != nil && !strings.Contains(err.Error(), c.failure) {
			t.Errorf("%s: %q, %v", name, plot, err)
		}
	}
}
