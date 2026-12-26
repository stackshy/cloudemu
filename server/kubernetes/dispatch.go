package kubernetes

import (
	"io"
	"net/http"
	"strings"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// subresourceEviction is the Pod subresource whose body carries DeleteOptions.
const subresourceEviction = "eviction"

// serveCluster answers a request on one cluster. Resource requests go to the
// engine; the exec and attach streams and OpenShift's RPC endpoints still go
// through the cluster's own HTTP front.
func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, uid string, state *k8s.ClusterState) {
	if serveHealth(w, r) {
		return
	}

	route := parseRoute(r.URL.Path)

	del := &deleteOptions{}
	if route != nil && (r.Method == http.MethodDelete || route.Subresource == subresourceEviction) {
		del.opts, del.err = readDeleteOptions(r, route)
		r.Body = http.NoBody
	}

	if state.ServeOpenShift(w, r) {
		return
	}

	if route == nil {
		h.serveNonResource(w, r, uid)

		return
	}

	h.serveResource(w, r, uid, state, route, del)
}

// serveResource answers a request on a resource or one of its subresources.
func (h *Handler) serveResource(
	w http.ResponseWriter, r *http.Request, uid string, state *k8s.ClusterState, route *resourceRoute, del *deleteOptions,
) {
	req, err := newRequest(r, route, del)
	if err != nil {
		k8sstatus.WriteError(w, err)

		return
	}

	if state.ServeExec(w, r, &req) {
		return
	}

	if asksWatch(r) && route.Subresource == "" && h.serveWatch(w, r, uid, &req) {
		return
	}

	res, err := h.api.Do(r.Context(), uid, req)
	if err != nil {
		k8sstatus.WriteError(w, err)

		return
	}

	writeResult(w, r, res)
}

// writeResult writes an engine answer: JSON, a Table when the client asked for
// one, or plain text for a pod log.
func writeResult(w http.ResponseWriter, r *http.Request, res *k8s.Result) {
	if text, ok := res.Object.(string); ok {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		// The answer is text/plain (not HTML), so echoing path-derived names in
		// it carries no XSS risk.
		//nolint:gosec // G705: text/plain log echo, not an HTML sink.
		_, _ = io.WriteString(w, text)

		return
	}

	status := http.StatusOK
	if res.Created {
		status = http.StatusCreated
	}

	k8sstatus.WriteJSON(w, status, present(r, res))
}

// newRequest is the engine request for r on route.
func newRequest(r *http.Request, route *resourceRoute, del *deleteOptions) (k8s.Request, error) {
	req := k8s.Request{
		Verb:        verbOf(r.Method, route.Name),
		Group:       route.APIGroup,
		Version:     route.APIVersion,
		Resource:    route.Resource,
		Subresource: route.Subresource,
		Namespace:   route.Namespace,
		Name:        route.Name,
		Options:     queryOptions(r),
	}

	// The engine answers a parse error of the options where the apiserver
	// checks them, so it travels with the request.
	req.Options.Delete, req.Options.DeleteInvalid = del.opts, del.err

	if err := readBody(r, &req); err != nil {
		return k8s.Request{}, err
	}

	return req, nil
}

// verbOf is the Kubernetes verb of a method on a collection (no name) or an
// object. A method with no verb travels as its lowercase name.
func verbOf(method, name string) string {
	switch method {
	case http.MethodGet:
		if name == "" {
			return k8s.VerbList
		}

		return k8s.VerbGet
	case http.MethodPost:
		return k8s.VerbCreate
	case http.MethodPut:
		return k8s.VerbUpdate
	case http.MethodPatch:
		return k8s.VerbPatch
	case http.MethodDelete:
		if name == "" {
			return k8s.VerbDeleteCollection
		}

		return k8s.VerbDelete
	default:
		return strings.ToLower(method)
	}
}
