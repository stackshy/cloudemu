package emr

import (
	"context"
	"net/http"
)

// addTagsInput mirrors the SDK AddTagsInput.
type addTagsInput struct {
	ResourceID *string    `json:"ResourceId"`
	Tags       []tagInput `json:"Tags"`
}

// removeTagsInput mirrors the SDK RemoveTagsInput.
type removeTagsInput struct {
	ResourceID *string  `json:"ResourceId"`
	TagKeys    []string `json:"TagKeys"`
}

// addTagsHandler handles AddTags.
func (h *Handler) addTagsHandler(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *addTagsInput) (any, error) {
		if err := h.store.AddTags(ctx, deref(in.ResourceID), in.Tags); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

// removeTagsHandler handles RemoveTags.
func (h *Handler) removeTagsHandler(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *removeTagsInput) (any, error) {
		if err := h.store.RemoveTags(ctx, deref(in.ResourceID), in.TagKeys); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}
