package kubernetes

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Query parameters that page or stream a list.
const (
	queryWatch    = "watch"
	queryLimit    = "limit"
	queryContinue = "continue"
)

// registryDeleteCollection lists the objects the selectors match and deletes
// each one as a single delete would, so finalizers, cascades and watch events
// behave the same. Each delete receives the request's DeleteOptions. The
// answer is the list, which is never paged.
func (s *ClusterState) registryDeleteCollection(st *registryStore, req *Request) (*Result, error) {
	listReq := *req
	listReq.Verb = VerbList
	listReq.Options.Limit = 0
	listReq.Options.Continue = ""
	listReq.Options.Accept = ""

	res, err := s.registryList(st, req.Namespace, &listReq)
	if err != nil {
		return nil, err
	}

	list, _ := res.Object.(*unstructured.UnstructuredList)

	for i := range list.Items {
		del := *req
		del.Verb = VerbDelete
		del.Name = list.Items[i].GetName()

		// NotFound means an earlier delete in this loop already cascaded to it.
		if _, err := s.doRegistry(st, &del); err != nil && !cerrors.IsNotFound(err) {
			return nil, err
		}
	}

	return res, nil
}
