package resourceexplorer2

import (
	"net/http"
	"net/url"
	"strings"
)

const (
	tagsPathPrefix = "/tags/"
	arnPrefix      = "arn:aws:resource-explorer-2:"
)

// isTagsRequest reports whether r targets /tags/{ResourceArn} for a Resource
// Explorer ARN. The path is shared with other REST services, so only this
// service's ARNs are claimed.
func isTagsRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete {
		return false
	}

	return strings.HasPrefix(tagsARN(r), arnPrefix)
}

// tagsARN returns the ARN in a /tags/{ResourceArn} path, or "".
func tagsARN(r *http.Request) string {
	raw, ok := strings.CutPrefix(r.URL.EscapedPath(), tagsPathPrefix)
	if !ok {
		return ""
	}

	arn, err := url.PathUnescape(raw)
	if err != nil {
		return ""
	}

	return arn
}

// serveTags handles TagResource (POST), UntagResource (DELETE) and
// ListTagsForResource (GET) on /tags/{ResourceArn}.
func (h *Handler) serveTags(w http.ResponseWriter, r *http.Request) {
	arn := tagsARN(r)

	switch r.Method {
	case http.MethodGet:
		tags, err := h.rx.ListTagsForResource(r.Context(), arn)
		reply(w, tagsBody{Tags: nonNilTags(tags)}, err)
	case http.MethodPost:
		var req tagsBody
		if decode(w, r, &req) {
			reply(w, struct{}{}, h.rx.TagResource(r.Context(), arn, req.Tags))
		}
	default:
		reply(w, struct{}{}, h.rx.UntagResource(r.Context(), arn, r.URL.Query()["tagKeys"]))
	}
}
