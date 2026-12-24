package axon

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestStatusErrorSaysTheKindAndNotTheText(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":{"message":"too much of Zebulon","type":"rate_limit_error","code":"busy"}}`: `axon returned 429, type "rate_limit_error", code busy`,
		`{"error":{"message":"Zebulon","type":"upstream_error","code":null}}`:                 `axon returned 429, type "upstream_error", code <nil>`,
		`{"error":"Zebulon"}`: `axon returned 429, type "", code <nil>`,
		`Zebulon`:             `axon returned 429, type "", code <nil>`,
		``:                    `axon returned 429, type "", code <nil>`,
	} {
		if got := StatusError(&http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(body))}).Error(); got != want {
			t.Errorf("%s: %s", body, got)
		}
	}
}
