package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/owner"
)

// writeJSON encodes v as JSON and writes it to w with the given status code.
func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	body, err := json.Marshal(v)
	if err != nil {
		log.Error().Err(err).Msg("write json response")
		status, body = http.StatusInternalServerError, []byte(`{"error":"internal_error","code":500}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n')) // fails when the person has left
}

// writeError writes a standard JSON error response.
func writeError(w http.ResponseWriter, errCode, message string, status int) {
	writeJSON(w, status, models.ErrorResponse{
		Error:   errCode,
		Message: message,
		Code:    status,
	})
}

const (
	defaultPageSize = 20
	maxPageSize     = 100       // one request does not read the whole catalogue
	maxPage         = 1_000_000 // far behind the last one, and page times size is still a number
)

// pageOf returns which page of a list a request asks for, the first one is 1, and how many titles
// it has.
func pageOf(r *http.Request) (page, size int) {
	number := func(name string, missing, most int) int {
		v, err := strconv.Atoi(r.URL.Query().Get(name))
		if err != nil || v <= 0 {
			return missing
		}
		return min(v, most)
	}
	return number("page", 1, maxPage), number("limit", defaultPageSize, maxPageSize)
}

// storable tells whether PostgreSQL takes s as a text: it must be UTF-8 without a zero byte.
func storable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// ownerGone answers 401 if the account or the session behind a request is gone: the app then
// renews its sign-in and repeats the request once.
func ownerGone(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, owner.ErrGone) {
		return false
	}
	writeError(w, "unauthorized", "this sign-in is no longer valid", http.StatusUnauthorized)
	return true
}
