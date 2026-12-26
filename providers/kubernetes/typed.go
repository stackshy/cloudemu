package kubernetes

import (
	"encoding/json"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// typedDo is the hand-written handler of a typed resource, whatever its
// group, or nil for the rest.
func (s *ClusterState) typedDo(resource string) func(*Request) (*Result, error) {
	switch resource {
	case namespacesSegment:
		return s.doNamespaces
	case resourceConfigMaps:
		return s.doConfigMaps
	case resourcePods:
		return s.doPods
	case resourceSecrets:
		return s.doSecrets
	case resourceServiceAccounts:
		return s.doServiceAccounts
	case resourceServices:
		return s.doServices
	case resourceDeployments:
		return s.doDeployments
	case resourcePDBs:
		return s.doPDBs
	case resourceEndpoints:
		return s.doEndpoints
	default:
		return nil
	}
}

// Plural resource segments of the typed kinds (secrets and services are in
// selection.go).
const (
	resourceConfigMaps      = "configmaps"
	resourceServiceAccounts = "serviceaccounts"
	resourcePDBs            = "poddisruptionbudgets"
)

// namespacedKind is the dispatch of a namespaced typed kind: the group it is
// served under, the words its errors use and its verbs. A nil verb answers
// 405.
type namespacedKind struct {
	group string
	// plural names the collection, item the object, in 405 messages.
	plural, item string
	list         func(req *Request, namespace string) (*Result, error)
	create       func(req *Request, namespace string) (*Result, error)
	get          itemVerb
	update       itemVerb
	patch        itemVerb
	del          itemVerb
}

// itemVerb serves one verb on the object namespace/name.
type itemVerb func(req *Request, namespace, name string) (*Result, error)

// doNamespaced routes a request on a namespaced typed kind. A cluster-wide
// request only lists; the rest need an existing namespace.
func (s *ClusterState) doNamespaced(req *Request, k *namespacedKind) (*Result, error) {
	if req.Group != k.group || req.Version != apiVersionV1 {
		return nil, notFound("k8s api: " + k.plural + " are only served at " + k.groupVersionPath())
	}

	if req.Namespace == "" {
		if !req.reads() {
			return nil, methodNotAllowed("k8s api: " + k.plural + " cluster-wide: method not allowed: " + req.method())
		}

		return k.list(req, "")
	}

	if !s.namespaceExists(req.Namespace) {
		return nil, notFound("k8s api: namespace not found: " + req.Namespace)
	}

	if req.Name == "" {
		switch req.Verb {
		case VerbGet, VerbList:
			return k.list(req, req.Namespace)
		case VerbCreate:
			return k.create(req, req.Namespace)
		default:
			return nil, methodNotAllowed("k8s api: " + k.plural + " collection: method not allowed: " + req.method())
		}
	}

	op := k.itemOp(req.Verb)
	if op == nil {
		return nil, methodNotAllowed("k8s api: " + k.item + ": method not allowed: " + req.method())
	}

	return op(req, req.Namespace, req.Name)
}

// groupVersionPath is the path of the group-version the kind is served at.
func (k *namespacedKind) groupVersionPath() string {
	if k.group == "" {
		return "/api/" + apiVersionV1
	}

	return "/apis/" + k.group + "/" + apiVersionV1
}

// itemOp is the kind's handler of verb on one object, or nil for none.
func (k *namespacedKind) itemOp(verb string) itemVerb {
	switch verb {
	case VerbGet, VerbList:
		return k.get
	case VerbUpdate:
		return k.update
	case VerbPatch:
		return k.patch
	case VerbDelete:
		return k.del
	default:
		return nil
	}
}

// reads reports a get or a list.
func (r *Request) reads() bool { return r.Verb == VerbGet || r.Verb == VerbList }

// typedDeleteCollection reports whether the request is a deletecollection the
// typed handlers serve: only within one namespace, never for namespaces (the
// apiserver has none), and not for Endpoints, which this emulator keeps
// read-only because its controller owns them.
func (r *Request) typedDeleteCollection() bool {
	return r.Verb == VerbDeleteCollection && r.Namespace != "" && r.Resource != namespacesSegment && r.Resource != resourceEndpoints
}

// deleteTypedCollection lists the objects of a typed kind the selectors match
// and deletes each one through the kind's own delete handler, so finalizers,
// cascades and watch events behave as they do for a single delete. Each
// delete receives the request's DeleteOptions. The answer is the list, which
// is never paged.
func deleteTypedCollection(do func(*Request) (*Result, error), req *Request) (*Result, error) {
	listReq := *req
	listReq.Verb = VerbList
	listReq.Options.Limit = 0
	listReq.Options.Continue = ""

	res, err := do(&listReq)
	if err != nil {
		return nil, err
	}

	names, err := itemNames(res.Object)
	if err != nil {
		return nil, err
	}

	for _, name := range names {
		del := *req
		del.Verb = VerbDelete
		del.Name = name

		// NotFound means an earlier delete in this loop already cascaded to it.
		if _, err := do(&del); err != nil && !cerrors.IsNotFound(err) {
			return nil, err
		}
	}

	return &Result{Object: res.Object}, nil
}

// itemNames returns the names of a typed list's items.
func itemNames(list any) ([]string, error) {
	raw, err := json.Marshal(list)
	if err != nil {
		return nil, cerrors.New(cerrors.Internal, "k8s api: encode collection: "+err.Error())
	}

	var items struct {
		Items []struct {
			Metadata metav1.ObjectMeta `json:"metadata"`
		} `json:"items"`
	}

	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, cerrors.New(cerrors.Internal, "k8s api: decode collection: "+err.Error())
	}

	names := make([]string, 0, len(items.Items))
	for i := range items.Items {
		names = append(names, items.Items[i].Metadata.Name)
	}

	return names, nil
}

// typedPage filters and pages a typed list by the request's selectors, limit
// and continue token.
func typedPage[T any](s *ClusterState, items []T, req *Request) (page []T, cont string, err error) {
	sel, err := s.selectionFor(req)
	if err != nil {
		return nil, "", err
	}

	return pageOf(items, sel, req.Options.Limit, req.Options.Continue)
}

// resourceVersionSetter is satisfied by every typed *…List through the
// embedded metav1.ListMeta.
type resourceVersionSetter interface {
	runtime.Object
	SetResourceVersion(string)
}

// typedList stamps the list-level resourceVersion and answers the list.
// Callers hold s.mu.
func (s *ClusterState) typedList(list resourceVersionSetter) *Result {
	list.SetResourceVersion(s.clusterRVLocked())

	kind := list.GetObjectKind().GroupVersionKind().GroupKind()
	kind.Kind = strings.TrimSuffix(kind.Kind, "List")

	return &Result{Object: list, Kind: kind}
}

// typedObject answers one object that was read. obj must be the caller's own
// copy.
func typedObject(obj runtime.Object) *Result {
	return &Result{Object: obj, Kind: obj.GetObjectKind().GroupVersionKind().GroupKind()}
}

// rvForLocked returns the resourceVersion a typed create, update or patch
// stamps on its object. A real write advances the cluster counter; a server
// dry run must be side-effect-free, so it peeks the would-be value without
// consuming it. Callers hold s.mu.
func (s *ClusterState) rvForLocked(req *Request) string {
	if req.dryRun() {
		return s.peekClusterRVLocked()
	}

	return s.nextClusterRVLocked()
}
