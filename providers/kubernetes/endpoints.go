package kubernetes

import (
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// doEndpoints serves /api/v1/{namespaces/{ns}/endpoints|endpoints}.
//
// Endpoints are read-only from the SDK consumer's perspective in Wave 2:
// real apiserver lets you Create/Update them too, but the in-memory store
// auto-creates one per Service and tears it down on Service delete. We
// expose only Get / List / Watch so client-go Reflectors work.
func (s *ClusterState) doEndpoints(req *Request) (*Result, error) {
	if req.Group != "" || req.Version != apiVersionV1 {
		return nil, notFound("k8s api: endpoints are only served at /api/v1")
	}

	if req.Namespace == "" {
		if !req.reads() {
			return nil, methodNotAllowed("k8s api: endpoints cluster-wide: method not allowed: " + req.method())
		}

		return s.listEndpoints(req, "")
	}

	if !s.namespaceExists(req.Namespace) {
		return nil, notFound("k8s api: namespace not found: " + req.Namespace)
	}

	if req.Name == "" {
		if !req.reads() {
			return nil, methodNotAllowed("k8s api: endpoints collection is read-only in Wave 2: " + req.method())
		}

		return s.listEndpoints(req, req.Namespace)
	}

	if !req.reads() {
		return nil, methodNotAllowed("k8s api: endpoints are read-only in Wave 2: " + req.method())
	}

	return s.getEndpoints(req, req.Namespace, req.Name)
}

func (s *ClusterState) listEndpoints(req *Request, namespace string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, err := typedPage(s, s.collectEndpointsLocked(namespace), req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&corev1.EndpointsList{
		TypeMeta: metav1.TypeMeta{Kind: "EndpointsList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}, req), nil
}

func (s *ClusterState) collectEndpointsLocked(namespace string) []corev1.Endpoints {
	keys := make([]string, 0, len(s.endpoints))

	for k := range s.endpoints {
		if namespace == "" || strings.HasPrefix(k, namespace+"/") {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	items := make([]corev1.Endpoints, 0, len(keys))
	for _, k := range keys {
		items = append(items, *s.endpoints[k].DeepCopy())
	}

	return items
}

func (s *ClusterState) getEndpoints(req *Request, namespace, name string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ep, ok := s.endpoints[endpointsKey(namespace, name)]
	if !ok {
		return nil, notFound("k8s api: endpoints not found: " + namespace + "/" + name)
	}

	return s.typedObject(ep.DeepCopy(), req), nil
}

func endpointsKey(namespace, name string) string {
	return namespace + "/" + name
}

// newEndpointsObject builds the Endpoints stub auto-created for a Service.
// Subsets is left empty: there's no scheduler / Pod-IP allocation in Wave 2.
// Real apiserver lets the endpoints controller fill Subsets in once Pods
// match the Service selector and become Ready.
func (s *ClusterState) newEndpointsObject(namespace, name string) *corev1.Endpoints {
	return &corev1.Endpoints{
		TypeMeta: metav1.TypeMeta{Kind: "Endpoints", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         namespace,
			UID:               types.UID(newUID()),
			CreationTimestamp: s.now(),
			ResourceVersion:   s.nextClusterRVLocked(),
		},
	}
}
