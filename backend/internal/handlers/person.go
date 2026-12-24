package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"github.com/dynolabs-io/cinova/backend/internal/graph"
)

// PersonHandler handles person (actor/director) API requests.
type PersonHandler struct {
	repo *graph.Repository
}

// NewPersonHandler creates a new PersonHandler.
func NewPersonHandler(repo *graph.Repository) *PersonHandler {
	return &PersonHandler{repo: repo}
}

// GetPerson handles GET /api/v1/person/{id}
func (h *PersonHandler) GetPerson(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		writeError(w, "bad_request", "invalid person id", http.StatusBadRequest)
		return
	}

	person, err := h.repo.GetPerson(r.Context(), id)
	if err != nil {
		if errors.Is(err, graph.ErrNotFound) {
			writeError(w, "not_found", fmt.Sprintf("person %d not found", id), http.StatusNotFound)
			return
		}
		log.Error().Err(err).Ctx(r.Context()).Int("id", id).Msg("GetPerson")
		writeError(w, "internal_error", "failed to fetch person", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, person)
}
