package tmdb

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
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
