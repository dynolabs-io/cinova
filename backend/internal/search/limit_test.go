package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
)

// full refuses every search and keeps whom it was asked about.
type full struct {
	noCache
	owner *string
}

func (f full) CheckRateLimit(_ context.Context, owner string) (bool, int, error) {
	*f.owner = owner
	return false, 0, nil
}

func TestTheLimitCountsAccountsAndSessions(t *testing.T) {
	for name, tc := range map[string]struct {
		user, session string
		anonymous     bool
		want          string
	}{
		"signed in":              {"account", "", false, "account"},
		"signed in with session": {"account", "session", false, "account"},
		"anonymous":              {"session", "session", true, "session"},
	} {
		var asked string
		h := &Handler{redis: full{owner: &asked}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/search?q=heist", nil)
		h.SearchHandler(w, r.WithContext(auth.WithOwner(r.Context(), tc.user, tc.session, tc.anonymous)))
		if w.Code != http.StatusTooManyRequests || asked != tc.want {
			t.Errorf("%s: status %d, counted %q, want %q", name, w.Code, asked, tc.want)
		}
	}
}
