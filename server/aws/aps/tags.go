package aps

import (
	"encoding/json"
	"net/http"
	"strings"
)

// serveTags routes /tags/{resourceArn}. The ARN spans multiple path segments (it
// contains slashes), so rest is rejoined into the full ARN.
//
// TagResource is POST /tags/{resourceArn}, UntagResource is
// DELETE /tags/{resourceArn}?tagKeys=..., ListTagsForResource is GET.
func (h *Handler) serveTags(w http.ResponseWriter, r *http.Request, rest []string) {
	if len(rest) == 0 {
		notFoundPath(w, r.URL.Path)

		return
	}

	resourceArn := strings.Join(rest, "/")

	switch r.Method {
	case http.MethodPost:
		h.tagResource(w, r, resourceArn)
	case http.MethodDelete:
		h.untagResource(w, r, resourceArn)
	case http.MethodGet:
		h.listTagsForResource(w, r, resourceArn)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) tagResource(w http.ResponseWriter, r *http.Request, resourceArn string) {
	raw := map[string]json.RawMessage{}

	ctx, ok := decodeBody(w, r, &raw)
	if !ok {
		return
	}

	if err := h.aps.TagResource(ctx, resourceArn, tagsFromBody(raw)); err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) untagResource(w http.ResponseWriter, r *http.Request, resourceArn string) {
	tagKeys := r.URL.Query()["tagKeys"]

	if err := h.aps.UntagResource(r.Context(), resourceArn, tagKeys); err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) listTagsForResource(w http.ResponseWriter, r *http.Request, resourceArn string) {
	tags, err := h.aps.ListTagsForResource(r.Context(), resourceArn)
	if err != nil {
		writeErr(w, err)

		return
	}

	if tags == nil {
		tags = map[string]string{}
	}

	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}
