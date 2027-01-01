package apimanagement

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// Path-tail shapes of a writable child resource: .../{collection},
// .../{collection}/{id}, .../{apis|products}/{id}/{operations|policies} and
// .../{apis|products}/{id}/{operations|policies}/{name}.
const (
	nestedListSegs = 3
	nestedItemSegs = 4
)

// serveResource routes the writable child collections: apis, products,
// namedValues, backends, loggers, subscriptions, and what nests under an API
// or product (operations, policies).
func (h *Handler) serveResource(w http.ResponseWriter, r *http.Request, c *childScope) {
	switch len(c.segs) {
	case collectionSegs:
		h.listResources(w, r, c, c.segs[0])
	case itemSegs:
		h.serveResourceItem(w, r, c, c.segs[0], c.segs[1])
	case nestedListSegs:
		h.serveNested(w, r, c)
	case nestedItemSegs:
		key := strings.Join(c.segs[:nestedListSegs], "/")
		h.serveResourceItem(w, r, c, key, c.segs[nestedListSegs])
	default:
		unsupportedChild(w, strings.Join(c.segs, "/"))
	}
}

// serveNested serves the three-segment tails: the nested collections' lists and
// the listValue / listSecrets actions.
func (h *Handler) serveNested(w http.ResponseWriter, r *http.Request, c *childScope) {
	first, action := strings.ToLower(c.segs[0]), strings.ToLower(c.segs[2])

	switch {
	case first == segNamedValues && action == actListValue, first == segSubscriptions && action == actListSecrets:
		h.postSecrets(w, r, c, first)
	case first == segAPIs || first == segProducts:
		h.listResources(w, r, c, strings.Join(c.segs, "/"))
	default:
		unsupportedChild(w, strings.Join(c.segs, "/"))
	}
}

// postSecrets answers the POST actions that reveal a secret: a named value's
// value (listValue) and a subscription's keys (listSecrets).
func (h *Handler) postSecrets(w http.ResponseWriter, r *http.Request, c *childScope, coll string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}

	raw, err := h.store.ResourceSecrets(r.Context(), c.sub, c.rg, c.svc, coll, c.segs[1])
	if err != nil {
		writeErr(w, err)
		return
	}

	var p map[string]json.RawMessage
	if json.Unmarshal(raw, &p) != nil {
		p = map[string]json.RawMessage{}
	}

	out := map[string]json.RawMessage{}

	for _, f := range []string{"value", "keyVault", "primaryKey", "secondaryKey"} {
		if v, ok := p[f]; ok {
			out[f] = v
		}
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) listResources(w http.ResponseWriter, r *http.Request, c *childScope, key string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}

	items, err := h.store.ListResources(r.Context(), c.sub, c.rg, c.svc, key)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]childResponse, 0, len(items))
	for i := range items {
		out = append(out, toChildResponse(c.serviceID, key, &items[i]))
	}

	writeList(w, r, out, true)
}

func (h *Handler) serveResourceItem(w http.ResponseWriter, r *http.Request, c *childScope, key, name string) {
	switch {
	case isRead(r):
		item, err := h.store.GetResource(r.Context(), c.sub, c.rg, c.svc, key, name)
		if err != nil {
			writeErr(w, err)
			return
		}

		writeChild(w, r, http.StatusOK, item.Etag, toChildResponse(c.serviceID, key, &item))
	case r.Method == http.MethodPut || r.Method == http.MethodPatch:
		h.putResource(w, r, c, key, name)
	case r.Method == http.MethodDelete:
		existed, err := h.store.DeleteResource(r.Context(), c.sub, c.rg, c.svc, key, name, r.Header.Get("If-Match"))
		if err != nil {
			writeErr(w, err)
			return
		}

		// An API delete answers 204 either way: the 2022-08-01 armapimanagement
		// client accepts only 202/204 and go-azure-sdk (azurerm) only 200/204.
		if strings.EqualFold(key, segAPIs) {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		writeDeleted(w, existed)
	default:
		methodNotAllowed(w)
	}
}

// putResource serves PUT (create or replace, 201/200) and PATCH (merge, 200).
func (h *Handler) putResource(w http.ResponseWriter, r *http.Request, c *childScope, key, name string) {
	var req childRequest
	if !azurearm.DecodeJSON(w, r, &req) {
		return
	}

	item, created, err := h.store.PutResource(r.Context(), c.sub, c.rg, c.svc, key, name,
		req.Properties, r.Header.Get("If-Match"), r.Method == http.MethodPatch)
	if err != nil {
		writeErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	writeChild(w, r, status, item.Etag, toChildResponse(c.serviceID, key, &item))
}
