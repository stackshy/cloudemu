package resourceexplorer2

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire"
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
	maxTags        = 50
	maxTagKeyLen   = 128
	maxTagValueLen = 256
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

func validateTags(tags map[string]string) string {
	if len(tags) > maxTags {
		return "a resource can have at most 50 tags"
	}

	for k, v := range tags {
		if k == "" || len(k) > maxTagKeyLen {
			return "tag keys must be 1 to 128 characters"
		}

		if len(v) > maxTagValueLen {
			return "tag values must be at most 256 characters"
		}
	}

	return ""
}

// tagsOf returns the tag map of the view or index with the given ARN, and a
// setter that replaces it. ok is false when the ARN names neither.
func (h *Handler) tagsOf(arn string) (get func() map[string]string, set func(map[string]string), ok bool) {
	if v, found := h.views[arn]; found {
		return func() map[string]string { return v.Tags }, func(m map[string]string) { v.Tags = m }, true
	}

	for _, idx := range h.indexes {
		if idx.ARN == arn {
			return func() map[string]string { return idx.Tags }, func(m map[string]string) { idx.Tags = m }, true
		}
	}

	return nil, nil, false
}

// serveTags handles TagResource (POST), UntagResource (DELETE) and
// ListTagsForResource (GET) on /tags/{ResourceArn}.
func (h *Handler) serveTags(w http.ResponseWriter, r *http.Request) {
	arn, _ := tagsARN(r)

	var req struct {
		Tags map[string]string `json:"Tags"`
	}

	if r.Method == http.MethodPost && !wire.DecodeJSON(w, r, &req) {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	get, set, ok := h.tagsOf(arn)
	if !ok {
		wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "resource not found: "+arn)
		return
	}

	switch r.Method {
	case http.MethodGet:
		wire.WriteJSON(w, map[string]any{keyTags: nonNilTags(get())})
	case http.MethodPost:
		merged := nonNilTags(copyStringMap(get()))
		for k, v := range req.Tags {
			merged[k] = v
		}

		if msg := validateTags(merged); msg != "" {
			wire.WriteJSONError(w, http.StatusBadRequest, "ValidationException", msg)
			return
		}

		set(merged)
		wire.WriteJSON(w, map[string]any{})
	default:
		merged := copyStringMap(get())
		for _, k := range r.URL.Query()["tagKeys"] {
			delete(merged, k)
		}

		set(merged)
		wire.WriteJSON(w, map[string]any{})
	}
}

func nonNilTags(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}

	return m
}

func (h *Handler) associateDefaultView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if req.ViewArn == "" || len(req.ViewArn) > maxViewArnLen {
		wire.WriteJSONError(w, http.StatusBadRequest, "ValidationException", "ViewArn must be 1 to 1011 characters")
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if _, ok := h.views[req.ViewArn]; !ok {
		wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "view not found: "+req.ViewArn)
		return
	}

	h.defaultViewARN = req.ViewArn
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
		wire.WriteJSONError(w, http.StatusBadRequest, "ValidationException", "Arn must be 1 to 1011 characters")
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	for region, idx := range h.indexes {
		if idx.ARN != req.Arn {
			continue
		}

		delete(h.indexes, region)
		h.deleteViewsInRegion(region)

		wire.WriteJSON(w, deleteIndexOutput{
			Arn:         idx.ARN,
			State:       "DELETING",
			LastUpdated: time.Now().UTC().Format(time.RFC3339),
		})

		return
	}

	wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "index not found: "+req.Arn)
}

func (h *Handler) disassociateDefaultView(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.defaultViewARN = ""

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
		wire.WriteJSONError(w, http.StatusBadRequest, "ValidationException", "ViewArn must be 1 to 1011 characters")
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	v, ok := h.views[req.ViewArn]
	if !ok {
		wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "view not found: "+req.ViewArn)
		return
	}

	if req.Filters != nil {
		v.QueryString = req.Filters.FilterString
	}

	if req.IncludedProperties != nil {
		v.Included = propertyNames(*req.IncludedProperties)
	}

	v.UpdatedAt = time.Now().UTC()

	wire.WriteJSON(w, map[string]any{keyView: viewToWire(v, h.accountID)})
}

// deleteViewsInRegion drops every view of a Region, as DeleteIndex does in AWS,
// clearing the default view when it was one of them.
func (h *Handler) deleteViewsInRegion(region string) {
	marker := ":" + region + ":"

	for arn, v := range h.views {
		if !strings.Contains(arn, marker) {
			continue
		}

		delete(h.views, arn)
		delete(h.viewsByName, v.Name)

		if h.defaultViewARN == arn {
			h.defaultViewARN = ""
		}
	}
}
