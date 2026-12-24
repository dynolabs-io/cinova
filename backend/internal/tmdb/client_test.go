package tmdb

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

type failingTransport struct{ err error }

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

func TestErrorsDoNotContainTheAPIKey(t *testing.T) {
	down := errors.New("connection refused")
	for name, key := range map[string]string{"failed request": "secret-key", "invalid URL": "secret-key\n"} {
		c := NewClient(key)
		c.httpClient.Transport = failingTransport{down}
		_, err := c.GetMovieDetails(context.Background(), 949)
		if err == nil || strings.Contains(err.Error(), "secret-key") {
			t.Errorf("%s: error = %v", name, err)
		}
		if name == "failed request" && !errors.Is(err, down) {
			t.Errorf("%s: the cause is lost: %v", name, err)
		}
	}
}

type fileTransport []byte

func (f fileTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(f))}, nil
}

func TestOffersOfATitle(t *testing.T) {
	const offers = `"results":{"US":{"link":"https://example.com",
		"buy":[{"provider_id":2,"provider_name":"Apple TV","display_priority":4}],
		"rent":[{"provider_id":2,"provider_name":"Apple TV","display_priority":4}],
		"ads":[{"provider_id":73,"provider_name":"Tubi TV","logo_path":"/t.jpg","display_priority":9}],
		"free":[{"provider_id":191,"provider_name":"Kanopy","display_priority":7}],
		"flatrate":[{"provider_id":8,"provider_name":"Netflix","display_priority":0}]},
		"GB":{"ads":[{"provider_id":300,"provider_name":"Pluto TV"}]}}`
	all := []string{"8 Netflix flatrate", "191 Kanopy free", "73 Tubi TV ads", "2 Apple TV rent", "2 Apple TV buy"}
	ctx, c := context.Background(), NewClient("key")
	loaded := func(offers []models.Provider) []string {
		out := []string{}
		for _, p := range offers {
			out = append(out, fmt.Sprint(p.ProviderID, " ", p.ProviderName, " ", p.Type))
		}
		return out
	}

	// The loader reads the offers with the title
	c.httpClient.Transport = fileTransport(`{"id":949,"watch/providers":{` + offers + `}}`)
	film, err := c.GetMovieDetails(ctx, 949)
	if err != nil {
		t.Fatal(err)
	}
	show, err := c.GetTVShowDetails(ctx, 949)
	if err != nil {
		t.Fatal(err)
	}
	for country, want := range map[string][]string{"US": all, "GB": {"300 Pluto TV ads"}, "TR": {}} {
		if got := loaded(film.ProvidersForCountry(country)); !reflect.DeepEqual(got, want) {
			t.Errorf("film in %s: %q, want %q", country, got, want)
		}
		if got := loaded(show.ProvidersForCountry(country)); !reflect.DeepEqual(got, want) {
			t.Errorf("show in %s: %q, want %q", country, got, want)
		}
	}
	tubi := models.Provider{ProviderID: 73, ProviderName: "Tubi TV", LogoPath: "/t.jpg", DisplayPriority: 9, Type: "ads", Country: "US"}
	if got := film.ProvidersForCountry("US")[2]; got != tubi {
		t.Errorf("got %+v, want %+v", got, tubi)
	}

	// The notification run asks for them alone and stores them too
	c.httpClient.Transport = fileTransport(`{` + offers + `}`)
	byCountry, err := c.GetWatchProviders(ctx, 949, "movie")
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, p := range byCountry["US"] {
		got = append(got, fmt.Sprint(p.ProviderID, " ", p.ProviderName, " ", p.Type))
	}
	if !reflect.DeepEqual(got, all) || len(byCountry) != 2 {
		t.Errorf("alone: %q, want %q", got, all)
	}
}

func TestBulkExport(t *testing.T) {
	var file bytes.Buffer
	gz := gzip.NewWriter(&file)
	io.WriteString(gz, `{"id":1,"popularity":9}`+"\n"+`{"id":2,"popularity":1}`+"\n"+`{"id":3,"popularity":9,"adult":true}`+"\n")
	gz.Close()

	c := NewClient("key")
	c.httpClient.Transport = fileTransport(file.Bytes())
	if ids, err := c.GetBulkMovieIDs(context.Background(), 5); err != nil || !reflect.DeepEqual(ids, []int{1}) {
		t.Errorf("movies %v, %v", ids, err)
	}
	if ids, err := c.GetBulkTVShowIDs(context.Background(), 0); err != nil || !reflect.DeepEqual(ids, []int{1, 2, 3}) {
		t.Errorf("shows %v, %v", ids, err)
	}
	c.httpClient.Transport = fileTransport(file.Bytes()[:file.Len()-12])
	if ids, err := c.GetBulkMovieIDs(context.Background(), 0); err == nil {
		t.Errorf("a file that breaks off gave %v", ids)
	}
}
