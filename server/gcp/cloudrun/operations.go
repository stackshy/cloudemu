package cloudrun

import (
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
)

const (
	actionWait    = "wait"
	runTypePrefix = "type.googleapis.com/google.cloud.run."
)

// serveOperation serves the location operations collection: get, list and
// :wait. Every operation completes synchronously, so wait answers like get. A
// name this emulator never minted is 404.
func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request, p *crPath) {
	parent := "projects/" + p.project + "/locations/" + p.location

	switch {
	case p.name == "" && r.Method == http.MethodGet:
		h.listOperations(w, r, parent)
	case p.name != "" && p.action == "" && r.Method == http.MethodGet,
		p.name != "" && p.action == actionWait && r.Method == http.MethodPost:
		lro.ServeGet(w, h.ops, parent+"/operations/"+p.name)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (h *Handler) listOperations(w http.ResponseWriter, r *http.Request, parent string) {
	done, err := h.cr.OperationFilter(r.URL.Query().Get("filter"))
	if err != nil {
		writeErr(w, err)
		return
	}

	ops := h.ops.List(parent, func(response any) bool {
		m, ok := response.(map[string]any)
		if !ok {
			return false
		}

		typeURL, _ := m["@type"].(string)

		return strings.HasPrefix(typeURL, runTypePrefix)
	})

	if done != nil {
		ops = slices.DeleteFunc(ops, func(o map[string]any) bool { return o["done"] != *done })
	}

	items, next, err := pageConvert(h, r, ops, func(o *map[string]any) map[string]any { return *o })
	if err != nil {
		writeErr(w, err)
		return
	}

	out := map[string]any{"operations": items}

	if next != "" {
		out["nextPageToken"] = next
	}

	writeJSON(w, http.StatusOK, out)
}
