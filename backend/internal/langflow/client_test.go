package langflow

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// run asks a flow that gives this answer with this status. The text of a whole answer is what the
// component wrote.
func run(t *testing.T, status int, answer string) (*PipelineOutput, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "flow", "").Run(context.Background(), PipelineInput{Message: "a heist film"})
}

func component(text string) string {
	b, _ := json.Marshal(text)
	return `{"outputs":[{"outputs":[{"results":{"message":{"text":` + string(b) + `}}}]}]}`
}

func TestAnAnswerWithoutFilmsHasAList(t *testing.T) {
	for _, text := range []string{`{"reply":"Hi"}`, `{"reply":"Hi","suggestions":null}`} {
		out, err := run(t, http.StatusOK, component(text))
		if err != nil || out.Reply != "Hi" || out.Suggestions == nil || len(out.Suggestions) != 0 { // nil is null in the answer
			t.Errorf("%s: %+v, %v", text, out, err)
		}
	}
}
