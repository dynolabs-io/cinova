package wikidata

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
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
