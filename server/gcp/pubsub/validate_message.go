package pubsub

import (
	"net/http"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// validateMessageRequest is POST schemas:validateMessage. Exactly one of Name
// (a stored schema) and Schema (an ad-hoc one) is set.
type validateMessageRequest struct {
	Name     string  `json:"name"`
	Schema   *schema `json:"schema"`
	Message  string  `json:"message"` // base64
	Encoding string  `json:"encoding"`
}

func (h *Handler) validateMessage(w http.ResponseWriter, r *http.Request) {
	var req validateMessageRequest
	if !decodeJSONLimit(w, r, &req, maxPublishBodyBytes) {
		return
	}

	msg := mqdriver.GCPSchemaMessage{Name: req.Name, Message: req.Message, Encoding: req.Encoding}
	if req.Schema != nil {
		msg.Schema = &mqdriver.GCPSchema{Type: req.Schema.Type, Definition: req.Schema.Definition}
	}

	x, err := h.gcpExtras()
	if err == nil {
		err = x.ValidateSchemaMessage(r.Context(), &msg)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}
