package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"dna-vault/api/internal/store"
)

type eventJSON struct {
	ID        int64           `json:"id"`
	Actor     string          `json:"actor"`
	Action    string          `json:"action"`
	Detail    json.RawMessage `json:"detail"`
	CreatedAt time.Time       `json:"created_at"`
}

// events handles GET /packages/{id}/events: the audit trail of one package,
// oldest first. The portal draws its timeline from it.
func (h *handlers) events(c *gin.Context) {
	id := c.Param("id")
	if err := uuid.Validate(id); err != nil {
		writeError(c, http.StatusBadRequest, "bad_request", "The package id must be a UUID.")
		return
	}
	events, err := h.deps.Store.PackageEvents(c.Request.Context(), demoOwner, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(c, http.StatusNotFound, "not_found", "Package not found.")
		return
	}
	if err != nil {
		internalError(c, "list events", err)
		return
	}
	// GO: make(..., 0, n) gives an empty, non-nil slice. A nil slice would be
	// sent as JSON `null`; an empty one is sent as `[]`.
	out := make([]eventJSON, 0, len(events))
	for _, e := range events {
		out = append(out, eventJSON{ID: e.ID, Actor: e.Actor, Action: e.Action, Detail: e.Detail, CreatedAt: e.CreatedAt})
	}
	c.JSON(http.StatusOK, gin.H{"events": out})
}
