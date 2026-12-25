package resourceexplorer2

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

const (
	pathDeleteIndex             = "/DeleteIndex"
	pathUpdateView              = "/UpdateView"
	pathAssociateDefaultView    = "/AssociateDefaultView"
	pathDisassociateDefaultView = "/DisassociateDefaultView"

	keyTags    = "Tags"
	keyViewArn = "ViewArn"
	keyView    = "View"

	tagsPathPrefix = "/tags/"
	arnPrefix      = "arn:aws:resource-explorer-2:"
	maxViewArnLen  = 1011
)

type deleteIndexOutput struct {
	Arn         string `json:"Arn"`
	State       string `json:"State"`
	LastUpdated string `json:"LastUpdated"`
}

type includedProperty struct {
	Name string `json:"Name"`
}

func propertyNames(in []includedProperty) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		out = append(out, p.Name)
	}

	return out
}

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
		tags, err := h.rx.Tags(arn)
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

		if err := h.rx.TagResource(arn, req.Tags); err != nil {
			writeErr(w, err)
			return
		}

		wire.WriteJSON(w, map[string]any{})
	default:
		if err := h.rx.UntagResource(arn, r.URL.Query()["tagKeys"]); err != nil {
			writeErr(w, err)
			return
		}

		wire.WriteJSON(w, map[string]any{})
	}
}

func (h *Handler) associateDefaultView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if req.ViewArn == "" || len(req.ViewArn) > maxViewArnLen {
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", "ViewArn must be 1 to 1011 characters")
		return
	}

	if err := h.rx.AssociateDefaultView(req.ViewArn); err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyViewArn: req.ViewArn})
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
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", "Arn must be 1 to 1011 characters")
		return
	}

	idx, at, err := h.rx.DeleteIndex(req.Arn)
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

func (h *Handler) disassociateDefaultView(w http.ResponseWriter, _ *http.Request) {
	h.rx.DisassociateDefaultView()

	wire.WriteJSON(w, map[string]any{})
}

func (h *Handler) updateView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
		Filters *struct {
			FilterString string `json:"FilterString"`
		} `json:"Filters"`
		IncludedProperties *[]includedProperty `json:"IncludedProperties"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if req.ViewArn == "" || len(req.ViewArn) > maxViewArnLen {
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", "ViewArn must be 1 to 1011 characters")
		return
	}

	var query *string
	if req.Filters != nil {
		query = &req.Filters.FilterString
	}

	var included *[]string
	if req.IncludedProperties != nil {
		names := propertyNames(*req.IncludedProperties)
		included = &names
	}

	v, err := h.rx.UpdateView(req.ViewArn, query, included)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyView: viewToWire(v, h.accountID)})
}
