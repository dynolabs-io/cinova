package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestActionsNeedATitle(t *testing.T) {
	h := &InteractionHandler{} // without a repository: a request that got through would panic
	for name, handler := range map[string]http.HandlerFunc{"rate": h.Rate, "save": h.Save, "unsave": h.Unsave, "dismiss": h.Dismiss} {
		for _, title := range []string{
			`"tmdb_id":949`,
			`"tmdb_id":949,"media_type":""`,
			`"tmdb_id":949,"media_type":"tvshow"`,
			`"tmdb_id":949,"media_type":"Movie"`,
			`"tmdb_id":0,"media_type":"movie"`,
			`"media_type":"tv"`,
		} {
			rec := httptest.NewRecorder()
			handler(rec, httptest.NewRequest("POST", "/", strings.NewReader(`{`+title+`,"rating":"like"}`)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s of %s: status %d, want 400", name, title, rec.Code)
			}
		}
	}
	for _, mediaType := range []string{"movie", "tv"} {
		if rec := httptest.NewRecorder(); !namesTitle(rec, 949, mediaType) || rec.Body.Len() != 0 {
			t.Errorf("%s was refused: %s", mediaType, rec.Body)
		}
	}
}
