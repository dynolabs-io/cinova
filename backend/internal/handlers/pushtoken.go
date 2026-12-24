package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"

	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

var (
	expoTokenPattern = regexp.MustCompile(`^Expo(nent)?PushToken\[[^\[\]\s\x00]{1,200}\]$`)
	countryPattern   = regexp.MustCompile(`^[A-Z]{2}$`)
)

// pushDeviceStore is the part of the Postgres store that push registration needs.
type pushDeviceStore interface {
	SavePushDevice(ctx context.Context, d models.PushDevice) error
	DeleteOwnPushDevice(ctx context.Context, ownerID, token string) error
}

// PushTokenHandler handles device push token registration.
type PushTokenHandler struct {
	store pushDeviceStore
}

func NewPushTokenHandler(store pushDeviceStore) *PushTokenHandler {
	return &PushTokenHandler{store: store}
}

// RegisterPushToken handles POST /api/v1/me/push-token. The app sends it at every
// start and whenever the account, the region or a notification setting changes.
// Body: {"token": "ExponentPushToken[…]", "platform": "ios", "country": "US",
// "streaming": true, "recommendations": false}
func (h *PushTokenHandler) RegisterPushToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token           string `json:"token"`
		Platform        string `json:"platform"`
		Country         string `json:"country"`
		Streaming       bool   `json:"streaming"`
		Recommendations bool   `json:"recommendations"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, "bad_request", "cannot decode request body", http.StatusBadRequest)
		return
	}
	if !expoTokenPattern.MatchString(req.Token) {
		writeError(w, "bad_request", "token must be an Expo push token", http.StatusBadRequest)
		return
	}
	if !countryPattern.MatchString(req.Country) {
		writeError(w, "bad_request", "country must be a two-letter code", http.StatusBadRequest)
		return
	}
	if req.Platform != "ios" && req.Platform != "android" {
		writeError(w, "bad_request", "platform must be 'ios' or 'android'", http.StatusBadRequest)
		return
	}

	ownerID, ownerType := ownerInfo(r)
	err := h.store.SavePushDevice(r.Context(), models.PushDevice{
		Token: req.Token, OwnerID: ownerID, OwnerType: ownerType,
		Platform: req.Platform, Country: req.Country,
		Streaming: req.Streaming, Recommendations: req.Recommendations,
	})
	if ownerGone(w, err) {
		return
	}
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("RegisterPushToken")
		writeError(w, "internal_error", "failed to register device", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// DeletePushToken handles DELETE /api/v1/me/push-token, sent before signing out.
// Body: {"token": "ExponentPushToken[…]"}
func (h *PushTokenHandler) DeletePushToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !expoTokenPattern.MatchString(req.Token) {
		writeError(w, "bad_request", "token must be an Expo push token", http.StatusBadRequest)
		return
	}
	ownerID, _ := ownerInfo(r)
	if err := h.store.DeleteOwnPushDevice(r.Context(), ownerID, req.Token); err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("DeletePushToken")
		writeError(w, "internal_error", "failed to remove device", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
