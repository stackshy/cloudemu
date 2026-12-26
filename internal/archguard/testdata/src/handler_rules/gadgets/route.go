package gadgets

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/fixcodec"
	"github.com/stackshy/cloudemu/v2/services/gadgets/driver"
)

// route is the parsed URL path.
type route struct {
	segs       []string
	verb, name string
}

func (rt route) seg(i int) string {
	if i < len(rt.segs) {
		return rt.segs[i]
	}

	return ""
}

func (rt route) count() int { return len(rt.segs) }

const (
	segGadgets = "gadgets"
	segParts   = "parts"
	verbStop   = "stop"
)

func notFound(w http.ResponseWriter) {
	fixcodec.WriteError(w, http.StatusNotFound, "NotAuthorizedOrNotFound", "no such path")
}

// Every answer below but the marked ones says that no handler owns the
// request, in the styles the handler packages use.

func (h *Handler) serveRoute(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.seg(0) != segGadgets {
		notFound(w)
		return
	}

	switch {
	case rt.count() == 1:
		h.list(w, r, "")
	case rt.seg(1) == segParts:
		notFound(w)
	case rt.count() == 2 && rt.verb == "":
		h.get(w, r, rt.seg(1))
	default:
		notFound(w)
	}
}

func (h *Handler) serveVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.verb != verbStop {
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", "unsupported verb: "+rt.verb)
		return
	}

	h.get(w, r, rt.name)
}

func (h *Handler) serveParts(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 4 {
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", "no such path")
		return
	}

	h.servePart(w, r, parts)
}

func (h *Handler) servePart(w http.ResponseWriter, r *http.Request, p []string) {
	if len(p) == 0 || p[0] != "b" {
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", "unknown collection")
		return
	}

	h.get(w, r, p[1])
}

func scopeOf(p string) (string, bool) { return strings.CutSuffix(p, "/tags") }

func (h *Handler) serveScope(w http.ResponseWriter, r *http.Request) {
	scope, ok := scopeOf(r.URL.Path)
	if !ok {
		fixcodec.WriteError(w, http.StatusNotFound, "NotFound", "not a tags path")
		return
	}

	h.get(w, r, scope)
}

func (h *Handler) serveSub(w http.ResponseWriter, r *http.Request, rt route) bool {
	if rt.name == "" {
		return false
	}

	h.get(w, r, rt.name)

	return true
}

func (h *Handler) serveSubs(w http.ResponseWriter, r *http.Request, rt route) {
	if !h.serveSub(w, r, rt) {
		notFound(w)
	}
}

// bulkGadgets is a group of operations not every driver has.
func (h *Handler) bulk() (driver.BulkGadgets, bool) {
	b, ok := h.db.(driver.BulkGadgets)

	return b, ok
}

func (h *Handler) serveBulk(w http.ResponseWriter, r *http.Request, rt route) {
	b, ok := h.bulk()
	if !ok || rt.count() > 2 {
		fixcodec.WriteError(w, http.StatusBadRequest, "InvalidAction", "bulk")
		return
	}

	b.Run(r.Context())
}

// The rules a route value can break.

func (h *Handler) routeRules(w http.ResponseWriter, r *http.Request, rt route, in gadget) {
	if len(rt.name) > maxSize {
		fixcodec.WriteError(w, http.StatusBadRequest, "invalid", "the name is too long") // want
		return
	}

	if r.Method == http.MethodPost && in.Mode == "" {
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", "unknown mode") // want
		return
	}

	if r.Method != http.MethodPost || in.Mode == "SLOW" {
		fixcodec.WriteError(w, http.StatusNotFound, "notFound", "unknown mode") // want
		return
	}

	if h.byName[rt.name] == nil {
		notFound(w) // want
		return
	}

	if rt.count() > 2 {
		for name := range h.byName {
			if name == rt.name {
				h.get(w, r, name)
				return
			}
		}

		notFound(w) // want
	}
}
