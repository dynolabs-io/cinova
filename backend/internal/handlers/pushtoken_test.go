package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

type fakePushStore struct {
	saved []models.PushDevice
	err   error
}

func (f *fakePushStore) SavePushDevice(_ context.Context, d models.PushDevice) error {
	f.saved = append(f.saved, d)
	return f.err
}
func (f *fakePushStore) DeleteOwnPushDevice(context.Context, string, string) error { return nil }

func TestRegisterPushToken(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"valid":         {`{"token":"ExponentPushToken[abc-1_2]","platform":"ios","country":"GB","streaming":true}`, http.StatusOK},
		"not a token":   {`{"token":"abc","platform":"ios","country":"GB"}`, http.StatusBadRequest},
		"no country":    {`{"token":"ExponentPushToken[abc]","platform":"ios"}`, http.StatusBadRequest},
		"other country": {`{"token":"ExponentPushToken[abc]","platform":"ios","country":"gb"}`, http.StatusBadRequest},
		"no platform":   {`{"token":"ExponentPushToken[abc]","country":"GB"}`, http.StatusBadRequest},
	} {
		store := &fakePushStore{}
		rec := httptest.NewRecorder()
		NewPushTokenHandler(store).RegisterPushToken(rec, httptest.NewRequest("POST", "/", strings.NewReader(tc.body)))
		if rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d", name, rec.Code, tc.want)
		}
		if saved := len(store.saved) == 1; saved != (tc.want == http.StatusOK) {
			t.Errorf("%s: saved = %v", name, store.saved)
		}
		if tc.want == http.StatusOK {
			if d := store.saved[0]; d.Country != "GB" || !d.Streaming || d.Recommendations {
				t.Errorf("%s: device = %+v", name, d)
			}
		}
	}
}
