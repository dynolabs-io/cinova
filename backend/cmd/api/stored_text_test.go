package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// PostgreSQL refuses a text with a zero byte, and an index of it a long one. That is a mistake of the
// caller, not a failure of ours: the answer says so, and the log has no error.
func TestTextThatCannotBeStored(t *testing.T) {
	a := startAPI(t, func(w http.ResponseWriter, r *http.Request) {
		answer := `{"needs_clarification":true,"clarifying_question":"one\u0000two"}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}}})
	})
	status, answer := a.ask(t, http.MethodPost, "/api/v1/auth/anonymous", "", "{}")
	if status != http.StatusCreated {
		t.Fatalf("anonymous: status %d", status)
	}
	token := answer["access_token"].(string)

	const zero = `\u0000`
	random := make([]byte, 6000) // PostgreSQL cannot make it shorter
	_, err := rand.Read(random)
	must(t, err)
	long := base64.RawURLEncoding.EncodeToString(random)
	device := uuid.NewString()
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/auth/anonymous", `{"device_id":"a` + zero + `"}`, http.StatusBadRequest},
		{"POST", "/auth/anonymous", `{"device_id":"` + zero + device + zero + `"}`, http.StatusBadRequest},
		{"POST", "/auth/anonymous", `{"device_id":"` + long + `"}`, http.StatusBadRequest},
		{"POST", "/auth/anonymous", `{"device_id":"` + device + `"}`, http.StatusCreated},
		{"POST", "/auth/anonymous", `{"device_id":"unknown"}`, http.StatusCreated},
		{"POST", "/auth/signup", `{"email":"a` + zero + `@example.com","password":"right password"}`, http.StatusBadRequest},
		{"POST", "/auth/signup", `{"email":"` + long + `@example.com","password":"right password"}`, http.StatusBadRequest},
		{"POST", "/auth/signup", `{"email":"a@example.com","password":"right password","display_name":"a` + zero + `"}`, http.StatusBadRequest},
		// Clients without a device ID send a placeholder, and must get in
		{"POST", "/auth/signup", `{"email":"a@example.com","password":"right password","display_name":"Ann","session_uuid":"` + zero + device + zero + `"}`, http.StatusCreated},
		{"POST", "/auth/login", `{"email":"a@example.com","password":"right password","session_uuid":"` + zero + device + zero + `"}`, http.StatusOK},
		{"POST", "/auth/login", `{"email":"a@example.com","password":"right password","session_uuid":"unknown"}`, http.StatusOK},
		{"POST", "/auth/login", `{"email":"a` + zero + `@example.com","password":"right password"}`, http.StatusBadRequest},
		{"POST", "/me/chat", `{"message":"heist` + zero + `"}`, http.StatusBadRequest},
		{"POST", "/me/chat/stream", `{"message":"heist` + zero + `"}`, http.StatusBadRequest},
		{"POST", "/me/chat", `{"message":"heist","conv_id":"a` + zero + `"}`, http.StatusBadRequest},
		{"POST", "/me/chat/stream", `{"message":"heist","conv_id":"a` + zero + `"}`, http.StatusBadRequest},
		{"GET", "/me/chat/sessions/a%00/messages", "", http.StatusNotFound},
		{"GET", "/me/chat/sessions/a%FF/messages", "", http.StatusNotFound},
		{"POST", "/me/push-token", `{"token":"ExponentPushToken[a` + zero + `]","platform":"ios","country":"GB"}`, http.StatusBadRequest},
		{"DELETE", "/me/push-token", `{"token":"ExponentPushToken[a` + zero + `]"}`, http.StatusBadRequest},
		{"POST", "/me/push-token", `{"token":"ExponentPushToken[a]","platform":"ios","country":"GB"}`, http.StatusOK},
		{"DELETE", "/me/push-token", `{"token":"ExponentPushToken[a]"}`, http.StatusOK},
		// These clean the text instead
		{"GET", "/discover/mosaic?genre=a%00%FF", "", http.StatusOK},
		{"GET", "/recommend?country=%00%FF", "", http.StatusOK},
		{"GET", "/trending?country=%00%FF", "", http.StatusOK},
		{"GET", "/award/Q%00%FF/winners", "", http.StatusNotFound},
	} {
		if status, _ := a.ask(t, c.method, "/api/v1"+c.path, token, c.body); status != c.want {
			t.Errorf("%s %s %.200s: status %d, want %d", c.method, c.path, c.body, status, c.want)
		}
	}

	// The model's answer is not the caller's mistake: it is kept without the zero byte
	if status, _ := a.ask(t, http.MethodPost, "/api/v1/me/chat", token, `{"message":"heist","conv_id":"c"}`); status != http.StatusOK {
		t.Errorf("chat: status %d", status)
	}
	_, answer = a.ask(t, http.MethodGet, "/api/v1/me/chat/sessions/c/messages", token, "")
	kept, _ := json.Marshal(answer["messages"])
	if !strings.Contains(string(kept), `"onetwo"`) {
		t.Errorf("the conversation has %s", kept)
	}

	a.stop(t)
	for _, line := range a.lines(t) {
		if line["level"] == "error" {
			t.Errorf("an error in the log: %v", line)
		}
	}
}

// Nobody fills the memory of the server with one request.
func TestRequestsHaveASize(t *testing.T) {
	a := startAPI(t, echo, "GROQ_API_KEY=none")
	status, answer := a.ask(t, http.MethodPost, "/api/v1/auth/anonymous", "", "{}")
	if status != http.StatusCreated {
		t.Fatalf("anonymous: status %d", status)
	}
	token := answer["access_token"].(string)
	form := func(size int) string {
		return "--b\r\nContent-Disposition: form-data; name=\"other\"; filename=\"a.m4a\"\r\n\r\n" + strings.Repeat("x", size) + "\r\n--b--\r\n"
	}
	for _, c := range []struct {
		path, body string
		status     int
		says       string
	}{
		{"/auth/anonymous", `{"other":"` + strings.Repeat("x", maxJSON-100) + `"}`, http.StatusCreated, ""},
		{"/auth/anonymous", `{"other":"` + strings.Repeat("x", maxJSON) + `"}`, http.StatusBadRequest, ""},
		{"/me/chat", `{"message":"heist","other":"` + strings.Repeat("x", maxJSON-100) + `"}`, http.StatusOK, ""},
		{"/me/chat", `{"message":"heist","other":"` + strings.Repeat("x", maxJSON) + `"}`, http.StatusBadRequest, ""},
		// A recording may be large. This form has none, so nobody is asked to write it down
		{"/me/stt", form(25 << 20), http.StatusBadRequest, "audio field missing"},
		{"/me/stt", form(maxRecording), http.StatusBadRequest, "bad request"},
	} {
		status, says := a.send(t, "/api/v1"+c.path, token, "multipart/form-data; boundary=b", c.body)
		if status != c.status || !strings.Contains(says, c.says) {
			t.Errorf("%s with %d bytes: status %d, want %d, says %.100s", c.path, len(c.body), status, c.status, says)
		}
	}
	// The recordings have a route beside /me, and both are found
	if status, _ := a.ask(t, http.MethodGet, "/api/v1/me/stt", token, ""); status != http.StatusMethodNotAllowed {
		t.Errorf("GET /me/stt: status %d", status)
	}
	if status, _ := a.ask(t, http.MethodDelete, "/api/v1/me", token, ""); status != http.StatusForbidden {
		t.Errorf("DELETE /me without an account: status %d", status)
	}
	// The same size for a caller inside the cluster
	big := `{"country":"US","other":"` + strings.Repeat("x", maxJSON) + `"}`
	if status, _ := a.send(t, "/internal/v1/candidates", "", "application/json", big); status != http.StatusBadRequest {
		t.Errorf("candidates: status %d", status)
	}
}

// send posts a body of any type and returns the status and the answer as it is.
func (a *api) send(t testing.TB, path, token, contentType, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, a.url+path, strings.NewReader(body))
	must(t, err)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	must(t, err)
	return resp.StatusCode, string(raw)
}
