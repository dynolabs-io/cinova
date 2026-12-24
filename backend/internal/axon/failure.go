package axon

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// Failure is how the gateway names an error. Its message is not read: it can repeat what a person
// wrote, and errors go to the log.
type Failure struct {
	Type string `json:"type"`
	Code any    `json:"code"` // a text, a number or nothing
}

func (f Failure) String() string {
	return fmt.Sprintf("type %q, code %v", f.Type, f.Code)
}

// StatusError is the error for an answer that is not 200.
func StatusError(resp *http.Response) error {
	var body struct {
		Error Failure `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body) // the status says enough without it
	return fmt.Errorf("axon returned %d, %s", resp.StatusCode, body.Error)
}
