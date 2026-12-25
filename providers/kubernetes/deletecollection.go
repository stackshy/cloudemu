package kubernetes

import (
	"bytes"
	"encoding/json"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// Query parameters that page or stream a list.
const (
	queryWatch    = "watch"
	queryLimit    = "limit"
	queryContinue = "continue"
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

// isDeleteCollection reports whether r is a deletecollection served here: only
// within one namespace for a namespaced kind, never for namespaces (the
// apiserver has none), and not for Endpoints, which this emulator keeps
// read-only because its controller owns them.
func (s *ClusterState) isDeleteCollection(r *http.Request, route *Route) bool {
	if r.Method != http.MethodDelete || route.Name != "" || route.Resource == namespacesSegment || route.Resource == resourceEndpoints {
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
// events behave as they do for a single delete. Each delete receives the
// request's DeleteOptions. It answers with the list.
func (s *ClusterState) deleteCollection(w http.ResponseWriter, r *http.Request, route *Route) {
	list := s.dispatchInternal(internalRequest(r, http.MethodGet), route)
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
		k8sstatus.WriteStatus(w, http.StatusInternalServerError, metav1.StatusReasonInternalError,
			"k8s api: decode collection: "+err.Error())

		return
	}

	for i := range items.Items {
		target := *route
		target.Name = items.Items[i].Metadata.Name

		// NotFound means an earlier delete in this loop already cascaded to it.
		res := s.dispatchInternal(internalRequest(r, http.MethodDelete), &target)
		if res.status >= http.StatusBadRequest && res.status != http.StatusNotFound {
			res.replay(w)

			return
		}
	}

	list.replay(w)
}

func (s *ClusterState) dispatchInternal(req *http.Request, route *Route) *bufferedResponse {
	res := newBufferedResponse()
	s.dispatchResource(res, req, route)

	return res
}

// internalRequest derives one JSON list or delete from a deletecollection
// request. It keeps r's selectors and delete options (query and context) but
// not its paging, so the whole collection is deleted.
func internalRequest(r *http.Request, method string) *http.Request {
	req := r.Clone(r.Context())
	req.Method = method
	req.Body = http.NoBody
	req.ContentLength = 0
	req.Header.Set("Accept", contentTypeJSON)

	q := req.URL.Query()
	for _, param := range []string{queryWatch, queryLimit, queryContinue} {
		q.Del(param)
	}

	req.URL.RawQuery = q.Encode()

	return req
}
