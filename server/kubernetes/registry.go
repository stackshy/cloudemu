package kubernetes

import (
	"net/http"
	"strings"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// subresourceEviction is the Pod subresource whose body carries DeleteOptions.
const subresourceEviction = "eviction"

// serveCluster answers a request on one cluster. The generic verbs on
// registry-backed kinds go to the engine through APIServer.Do; the paths that
// have not moved yet go through the cluster's own HTTP front.
func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, uid string, state *k8s.ClusterState) {
	route, resource := k8s.ParseRoute(r.URL.Path)

	del := &deleteOptions{}
	if resource && (r.Method == http.MethodDelete || route.Subresource == subresourceEviction) {
		// The cluster answers a parse error where the apiserver checks its
		// options, so it travels with the request.
		del.opts, del.err = readDeleteOptions(r, &route)
		r = r.WithContext(k8s.WithDeleteOptions(r.Context(), &del.opts, del.err))
		r.Body = http.NoBody
	}

	if state.Serve(w, r) {
		return
	}

	req, err := newRequest(r, &route, del)
	if err != nil {
		k8sstatus.WriteError(w, err)

		return
	}

	res, err := h.api.Do(r.Context(), uid, req)
	if err != nil {
		k8sstatus.WriteError(w, err)

		return
	}

	status := http.StatusOK
	if res.Created {
		status = http.StatusCreated
	}

	k8sstatus.WriteJSON(w, status, res.Object)
}

// newRequest is the engine request for r on route.
func newRequest(r *http.Request, route *k8s.Route, del *deleteOptions) (k8s.Request, error) {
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

	req.Options.Delete = del.opts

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
