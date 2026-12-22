package kubernetes

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// bufferedResponse captures the response of an internally dispatched request.
type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedResponse() *bufferedResponse {
	return &bufferedResponse{header: http.Header{}, status: http.StatusOK}
}

func (b *bufferedResponse) Header() http.Header         { return b.header }
func (b *bufferedResponse) WriteHeader(status int)      { b.status = status }
func (b *bufferedResponse) Write(p []byte) (int, error) { return b.body.Write(p) }

func (b *bufferedResponse) replay(w http.ResponseWriter) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(b.status)
	_, _ = w.Write(b.body.Bytes())
}

// isDeleteCollection reports whether r is a deletecollection the apiserver
// offers: not for namespaces or the controller-owned endpoints, and only within
// one namespace for a namespaced kind.
func (s *ClusterState) isDeleteCollection(r *http.Request, route *Route) bool {
	if r.Method != http.MethodDelete || route.Name != "" || route.Resource == "namespaces" || route.Resource == "endpoints" {
		return false
	}

	if route.Namespace != "" {
		return true
	}

	st := s.reg.lookup(route)

	return st != nil && !st.def.namespaced
}

// deleteCollection lists the objects the selectors match and deletes each one
// through the kind's own delete handler, so finalizers, cascades and watch
// events behave as they do for a single delete. It answers with the list.
func (s *ClusterState) deleteCollection(w http.ResponseWriter, r *http.Request, route *Route) {
	dryRun, ok := deleteDryRun(w, r)
	if !ok {
		return
	}

	list := s.dispatchInternal(r, route, http.MethodGet, dryRun)
	if list.status != http.StatusOK {
		list.replay(w)

		return
	}

	var items struct {
		Items []struct {
			Metadata metav1.ObjectMeta `json:"metadata"`
		} `json:"items"`
	}

	if err := json.Unmarshal(list.body.Bytes(), &items); err != nil {
		writeStatus(w, http.StatusInternalServerError, metav1.StatusReasonInternalError,
			"k8s api: decode collection: "+err.Error())

		return
	}

	for i := range items.Items {
		target := *route
		target.Name = items.Items[i].Metadata.Name

		// NotFound means an earlier delete in this loop already cascaded to it.
		res := s.dispatchInternal(r, &target, http.MethodDelete, dryRun)
		if res.status >= http.StatusBadRequest && res.status != http.StatusNotFound {
			res.replay(w)

			return
		}
	}

	list.replay(w)
}

// dispatchInternal runs one JSON list or delete on behalf of r. A list keeps
// r's selectors but not its paging, so the whole collection is deleted.
func (s *ClusterState) dispatchInternal(r *http.Request, route *Route, method string, dryRun bool) *bufferedResponse {
	req := r.Clone(r.Context())
	req.Method = method
	req.Body = http.NoBody
	req.Header.Set("Accept", contentTypeJSON)

	q := req.URL.Query()
	for _, param := range []string{"watch", "limit", "continue"} {
		q.Del(param)
	}

	if dryRun {
		q.Set("dryRun", dryRunQueryValue)
	}

	req.URL.RawQuery = q.Encode()

	res := newBufferedResponse()
	s.dispatchResource(res, req, route)

	return res
}

// deleteDryRun reads dryRun from the query or the DeleteOptions body, where
// client-go puts it.
func deleteDryRun(w http.ResponseWriter, r *http.Request) (dryRun, ok bool) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeBadRequest(w, "k8s api: read body: "+err.Error())

		return false, false
	}

	if len(body) == 0 {
		return isDryRun(r), true
	}

	r.Body = io.NopCloser(bytes.NewReader(body))

	var opts metav1.DeleteOptions
	if !readJSON(w, r, &opts) {
		return false, false
	}

	return isDryRun(r) || slices.Contains(opts.DryRun, metav1.DryRunAll), true
}
