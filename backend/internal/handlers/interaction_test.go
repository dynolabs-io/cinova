package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
	"github.com/dynolabs-io/cinova/backend/internal/models"
	"github.com/dynolabs-io/cinova/backend/internal/owner"
)

// failing is a repository that stores nothing.
type failing struct {
	titleActions
	scoringProfiles
	err error
}

func (f failing) RateTitle(context.Context, string, string, int, string, float64) error { return f.err }
func (f failing) SaveTitle(context.Context, string, string, int, string) error          { return f.err }
func (f failing) UnsaveTitle(context.Context, string, string, int, string) error        { return f.err }
func (f failing) DismissTitle(context.Context, string, string, int, string) error       { return f.err }
func (f failing) UpsertScoringProfile(context.Context, string, models.ScoringProfile) error {
	return f.err
}

// The app renews its sign-in after a 401 and repeats the request. After any other error it does not.
func TestWithoutAnOwnerAnActionIsUnauthorized(t *testing.T) {
	for want, err := range map[int]error{
		http.StatusUnauthorized:        fmt.Errorf("store action: %w", owner.ErrGone),
		http.StatusInternalServerError: errors.New("the database is away"),
	} {
		actions, profiles := &InteractionHandler{repo: failing{err: err}}, &ScoringHandler{repo: failing{err: err}}
		devices := NewPushTokenHandler(&fakePushStore{err: err})
		for name, handler := range map[string]http.HandlerFunc{
			"rate": actions.Rate, "save": actions.Save, "unsave": actions.Unsave, "dismiss": actions.Dismiss,
			"profile": profiles.SetScoringProfile, "device": devices.RegisterPushToken,
		} {
			req := httptest.NewRequest("POST", "/", strings.NewReader(`{"tmdb_id":949,"media_type":"movie","rating":"like","preset":"cinephile",
				"token":"ExponentPushToken[abc]","platform":"ios","country":"GB"}`))
			rec := httptest.NewRecorder()
			handler(rec, req.WithContext(auth.WithOwner(req.Context(), "ann", "", false)))
			if rec.Code != want {
				t.Errorf("%s after %q: status %d, want %d", name, err, rec.Code, want)
			}
		}
	}
}

func TestAGuestActsAsASession(t *testing.T) {
	for anonymous, want := range map[bool][2]string{true: {"phone", "Session"}, false: {"ann", "User"}} {
		req := httptest.NewRequest("POST", "/", nil)
		id, kind := ownerInfo(req.WithContext(auth.WithOwner(req.Context(), "ann", "phone", anonymous)))
		if got := [2]string{id, kind}; got != want {
			t.Errorf("anonymous %v: %v, want %v", anonymous, got, want)
		}
	}
}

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
