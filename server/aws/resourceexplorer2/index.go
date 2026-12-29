package resourceexplorer2

import (
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

type deleteIndexOutput struct {
	Arn         string `json:"Arn"`
	State       string `json:"State"`
	LastUpdated string `json:"LastUpdated"`
}

func (h *Handler) listIndexes(w http.ResponseWriter, r *http.Request) {
	indexes, err := h.rx.ListIndexes(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]map[string]any, 0, len(indexes))
	for _, idx := range indexes {
		out = append(out, map[string]any{
			keyArn:    idx.ARN,
			keyRegion: idx.Region,
			keyType:   idx.Type,
		})
	}

	wire.WriteJSON(w, map[string]any{"Indexes": out})
}

func (h *Handler) getIndex(w http.ResponseWriter, r *http.Request) {
	idx, err := h.rx.GetIndex(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		keyArn:        idx.ARN,
		keyRegion:     idx.Region,
		keyType:       idx.Type,
		keyState:      "ACTIVE",
		keyCreatedAt:  idx.CreatedAt.Format(time.RFC3339),
		"LastUpdated": idx.CreatedAt.Format(time.RFC3339),
		keyTags:       idx.Tags,
	})
}

// createIndex creates the LOCAL index for the calling region. Real Resource
// Explorer requires this before Search; the provider makes one up front, so
// this is idempotent: it returns the existing index rather than erroring.
func (h *Handler) createIndex(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tags map[string]string `json:"Tags"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	idx, err := h.rx.CreateIndex(r.Context(), req.Tags)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		keyArn:       idx.ARN,
		keyState:     "CREATING",
		keyCreatedAt: idx.CreatedAt.Format(time.RFC3339),
	})
}

// deleteIndex removes the index with the given ARN. The response reports the
// index as DELETING, as the real service does while it tears the index down.
func (h *Handler) deleteIndex(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Arn string `json:"Arn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if req.Arn == "" || len(req.Arn) > maxViewArnLen {
		awsjson.WriteCErr(w, errorTable(), cerrors.New(cerrors.InvalidArgument, "Arn must be 1 to 1011 characters"))
		return
	}

	idx, at, err := h.rx.DeleteIndex(r.Context(), req.Arn)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, deleteIndexOutput{
		Arn:         idx.ARN,
		State:       "DELETING",
		LastUpdated: at.Format(time.RFC3339),
	})
}
