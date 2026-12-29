package resourceexplorer2

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

const (
	pathDeleteIndex             = "/DeleteIndex"
	pathUpdateView              = "/UpdateView"
	pathAssociateDefaultView    = "/AssociateDefaultView"
	pathDisassociateDefaultView = "/DisassociateDefaultView"

	keyTags      = "Tags"
	keyViewArn   = "ViewArn"
	keyView      = "View"
	keyArn       = "Arn"
	keyRegion    = "Region"
	keyType      = "Type"
	keyState     = "State"
	keyCreatedAt = "CreatedAt"

	tagsPathPrefix = "/tags/"
	arnPrefix      = "arn:aws:resource-explorer-2:"
	maxViewArnLen  = 1011
)

// isTagsRequest reports whether r targets /tags/{ResourceArn} for a Resource
// Explorer ARN. The path is shared with other REST services, so only this
// service's ARNs are claimed.
func isTagsRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete {
		return false
	}

	arn, ok := tagsARN(r)

	return ok && strings.HasPrefix(arn, arnPrefix)
}

func tagsARN(r *http.Request) (string, bool) {
	p := r.URL.EscapedPath()
	if !strings.HasPrefix(p, tagsPathPrefix) {
		return "", false
	}

	arn, err := url.PathUnescape(strings.TrimPrefix(p, tagsPathPrefix))
	if err != nil || arn == "" {
		return "", false
	}

	return arn, true
}

// serveTags handles TagResource (POST), UntagResource (DELETE) and
// ListTagsForResource (GET) on /tags/{ResourceArn}.
func (h *Handler) serveTags(w http.ResponseWriter, r *http.Request) {
	arn, _ := tagsARN(r)

	switch r.Method {
	case http.MethodGet:
		tags, err := h.rx.ListTagsForResource(r.Context(), arn)
		if err != nil {
			writeErr(w, err)
			return
		}

		if tags == nil {
			tags = map[string]string{}
		}

		wire.WriteJSON(w, map[string]any{keyTags: tags})
	case http.MethodPost:
		var req struct {
			Tags map[string]string `json:"Tags"`
		}

		if !wire.DecodeJSON(w, r, &req) {
			return
		}

		if err := h.rx.TagResource(r.Context(), arn, req.Tags); err != nil {
			writeErr(w, err)
			return
		}

		wire.WriteJSON(w, map[string]any{})
	default:
		if err := h.rx.UntagResource(r.Context(), arn, r.URL.Query()["tagKeys"]); err != nil {
			writeErr(w, err)
			return
		}

		wire.WriteJSON(w, map[string]any{})
	}
}
