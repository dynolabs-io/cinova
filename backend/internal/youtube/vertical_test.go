package youtube

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type answers func(*http.Request) (int, string)

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := a(r)
	if status == 0 {
		return nil, errors.New(body)
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestFindVerticalTrailer(t *testing.T) {
	const found = `{"items":[{"id":{"videoId":"abc"}}]}`
	video := func(height string) string {
		return `{"items":[{"snippet":{"title":"HEAT | Trailer"},"player":{"embedWidth":"1080","embedHeight":"` + height + `"},` +
			`"contentDetails":{"duration":"PT1M"},"status":{"embeddable":true}}]}`
	}
	for name, c := range map[string]struct {
		search, video int
		searchBody    string
		videoBody     string
		key, failure  string
	}{
		"portrait":           {200, 200, found, video("1920"), "abc", ""},
		"landscape":          {200, 200, found, video("608"), "", ""},
		"nothing there":      {200, 200, `{"items":[]}`, "", "", ""},
		"wrong key":          {400, 200, "API key not valid", "", "", "API key not valid"},
		"key not allowed":    {403, 200, `{"reason":"accessNotConfigured"}`, "", "", "accessNotConfigured"},
		"blocked key":        {403, 200, "Consumer 'api_key:secret' has been suspended", "", "", "suspended"},
		"day is used up":     {403, 200, `{"reason":"quotaExceeded"}`, "", "", ErrQuotaExceeded.Error()},
		"no more searches":   {429, 200, "Search Queries per day", "", "", ErrQuotaExceeded.Error()},
		"used up at a video": {200, 403, found, `{"reason":"quotaExceeded"}`, "", ErrQuotaExceeded.Error()},
		"no connection":      {0, 200, "no route", "", "", "no route"},
	} {
		f := NewVerticalFinder("secret")
		f.httpClient.Transport = answers(func(r *http.Request) (int, string) {
			if strings.HasSuffix(r.URL.Path, "/search") {
				return c.search, c.searchBody
			}
			return c.video, c.videoBody
		})
		key, err := f.FindVerticalTrailer("Heat", 1995)
		if key != c.key || (err != nil) != (c.failure != "") || err != nil && !strings.Contains(err.Error(), c.failure) {
			t.Errorf("%s: %q, %v", name, key, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the error shows the key: %v", name, err)
		}
	}
}
