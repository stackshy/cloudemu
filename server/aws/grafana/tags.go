package grafana

import (
	"net/http"
	"strings"
)

// tagResourceRequest is the TagResource request body.
type tagResourceRequest struct {
	Tags map[string]string `json:"tags"`
}

// tagARN rejoins the ARN of a /tags/{resourceArn} path, which spans several
// segments when its slash is not escaped.
func tagARN(segs []string) string {
	return strings.Join(segs[1:], "/")
}

func (h *Handler) tagResource(w http.ResponseWriter, r *http.Request, segs []string) {
	var req tagResourceRequest
	if !decodeBody(w, r, &req) {
		return
	}

	if err := h.g.TagResource(r.Context(), tagARN(segs), req.Tags); err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) untagResource(w http.ResponseWriter, r *http.Request, segs []string) {
	tagKeys := r.URL.Query()["tagKeys"]

	if err := h.g.UntagResource(r.Context(), tagARN(segs), tagKeys); err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) listTagsForResource(w http.ResponseWriter, r *http.Request, segs []string) {
	tags, err := h.g.ListTagsForResource(r.Context(), tagARN(segs))
	if err != nil {
		writeErr(w, err)

		return
	}

	if tags == nil {
		tags = map[string]string{}
	}

	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}
