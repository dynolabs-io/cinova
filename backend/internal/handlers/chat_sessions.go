package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/auth"
	"github.com/dynolabs-io/cinova/backend/internal/chat"
	"github.com/dynolabs-io/cinova/backend/internal/models"
)

const (
	maxConvIDLen         = 128
	chatSessionsLimit    = 50
	chatSessionMsgsLimit = 200
)

// conversationID returns the conversation a message belongs to. Clients that send
// none get one conversation per owner: the anonymous session, or the user, whose
// tokens carry no session ID. ok is false when the client's ID is too long or cannot be stored.
func conversationID(requested, userID, sessionID string) (id string, ok bool) {
	switch {
	case requested != "":
		return requested, len(requested) <= maxConvIDLen && storable(requested)
	case sessionID != "":
		return sessionID, true
	default:
		return userID, true
	}
}

// chatOwner identifies the caller as the owner of chat messages.
func chatOwner(r *http.Request) models.ChatOwner {
	owner := models.ChatOwner{SessionID: auth.SessionIDFromCtx(r.Context())}
	if !auth.IsAnonymousFromCtx(r.Context()) {
		owner.UserID = auth.UserIDFromCtx(r.Context())
	}
	return owner
}

// ListSessions handles GET /api/v1/me/chat/sessions, the caller's most recent conversations.
func (h *ChatHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := h.pg.ListChatSessions(r.Context(), chatOwner(r), chatSessionsLimit)
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("chat sessions: list")
		writeError(w, "internal_error", "failed to fetch chat sessions", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"sessions": sessions})
}

// GetSessionMessages handles GET /api/v1/me/chat/sessions/{conv_id}/messages.
// A conversation of someone else looks the same as one that does not exist.
func (h *ChatHandler) GetSessionMessages(w http.ResponseWriter, r *http.Request) {
	convID := chi.URLParam(r, "conv_id")
	if !storable(convID) {
		writeError(w, "not_found", "conversation not found", http.StatusNotFound)
		return
	}
	messages, err := h.pg.GetChatHistory(r.Context(), chatOwner(r), convID, chatSessionMsgsLimit)
	if err != nil {
		log.Error().Err(err).Ctx(r.Context()).Msg("chat sessions: messages")
		writeError(w, "internal_error", "failed to fetch chat messages", http.StatusInternalServerError)
		return
	}
	if len(messages) == 0 {
		writeError(w, "not_found", "conversation not found", http.StatusNotFound)
		return
	}
	for i := range messages {
		if messages[i].Role == "assistant" {
			messages[i].Content = chat.DisplayReply(messages[i].Content)
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"conv_id": convID, "messages": messages})
}
