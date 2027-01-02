package kubernetes

import (
	"slices"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// namespacesSegment is the plural of the Namespace kind, which also names the
// namespace segment of a resource path.
const namespacesSegment = "namespaces"

// doNamespaces serves /api/v1/namespaces[/name]. Namespaces are
// cluster-scoped, so the request's namespace is ignored.
func (s *ClusterState) doNamespaces(req *Request) (*Result, error) {
	if req.Group != "" || req.Version != apiVersionV1 {
		return nil, notFound("namespaces are only served at /api/v1")
	}

	if req.Name == "" {
		switch req.Verb {
		case VerbGet, VerbList:
			return s.listNamespaces(req)
		case VerbCreate:
			return s.createNamespace(req)
		default:
			return nil, methodNotAllowed("namespaces collection: method not allowed: " + req.method())
		}
	}

	switch req.Verb {
	case VerbGet, VerbList:
		return s.getNamespace(req, req.Name)
	case VerbUpdate:
		return s.updateNamespace(req, req.Name)
	case VerbPatch:
		return s.patchNamespace(req, req.Name)
	case VerbDelete:
		return s.deleteNamespace(req, req.Name)
	default:
		return nil, methodNotAllowed("namespace item: method not allowed: " + req.method())
	}
}

// collectNamespacesLocked snapshots all namespaces. Callers hold s.mu.
func (s *ClusterState) collectNamespacesLocked() []corev1.Namespace {
	items := make([]corev1.Namespace, 0, len(s.namespaces))
	for _, n := range s.namespaces {
		items = append(items, *n.DeepCopy())
	}

	return items
}

func (s *ClusterState) createNamespace(req *Request) (*Result, error) {
	var in corev1.Namespace
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	if in.Name == "" {
		return nil, badRequest("namespace: metadata.name is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.namespaces[in.Name]; ok {
		return nil, objectAlreadyExists("", resourceNamespaces, in.Name)
	}

	ns := s.newNamespaceObject(in.Name)
	ns.Labels = in.Labels
	ns.Annotations = in.Annotations

	if req.dryRun() {
		return &Result{Object: ns.DeepCopy(), Created: true}, nil
	}

	s.namespaces[in.Name] = ns

	// Real apiserver auto-creates a "default" ServiceAccount in every new
	// namespace. Mirror that so `kubectl --namespace=<new>` finds an SA.
	sa := s.newServiceAccountObject(in.Name, "default")
	s.serviceAccounts[serviceAccountKey(in.Name, "default")] = sa

	s.wNamespaces.publish(EventAdded, "", *ns.DeepCopy())
	s.wServiceAccounts.publish(EventAdded, in.Name, *sa.DeepCopy())
	s.syncProjectLocked(in.Name)

	return &Result{Object: ns.DeepCopy(), Created: true}, nil
}

func (s *ClusterState) listNamespaces(req *Request) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	names := make([]string, 0, len(s.namespaces))
	for n := range s.namespaces {
		names = append(names, n)
	}

	sort.Strings(names)

	items := make([]corev1.Namespace, 0, len(names))
	for _, n := range names {
		// DeepCopy so callers can't reach back into our stored maps via the
		// returned Labels/Annotations references.
		items = append(items, *s.namespaces[n].DeepCopy())
	}

	items, cont, err := typedPage(s, items, req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&corev1.NamespaceList{
		TypeMeta: metav1.TypeMeta{Kind: "NamespaceList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}), nil
}

func (s *ClusterState) getNamespace(_ *Request, name string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, ok := s.namespaces[name]
	if !ok {
		return nil, objectNotFound("", resourceNamespaces, name)
	}

	return typedObject(ns.DeepCopy()), nil
}

func (s *ClusterState) updateNamespace(req *Request, name string) (*Result, error) {
	var in corev1.Namespace
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	// The body must carry exactly the URL's name (upstream checkName).
	if err := updateMismatch(in.Name, "", name, ""); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.namespaces[name]
	if !ok {
		return nil, objectNotFound("", resourceNamespaces, name)
	}

	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForLocked(req)
	in.TypeMeta = cur.TypeMeta
	// deletionTimestamp is server-owned: carry it forward so a finalizer-removing
	// PUT can't resurrect a Terminating namespace.
	in.DeletionTimestamp = cur.DeletionTimestamp

	if in.Status.Phase == "" {
		in.Status.Phase = corev1.NamespaceActive
	}

	if err := newFinalizersError("", "Namespace", cur, &in); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy()}, nil
	}

	// Last finalizer removed on a Terminating namespace → complete the delete.
	if finalizersDrained(&in.ObjectMeta) {
		s.deleteNamespaceLocked(&in)

		return &Result{Object: in.DeepCopy()}, nil
	}

	s.namespaces[name] = &in
	s.wNamespaces.publish(EventModified, "", *in.DeepCopy())

	return &Result{Object: in.DeepCopy()}, nil
}

func (s *ClusterState) patchNamespace(req *Request, name string) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.namespaces[name]
	if !ok {
		return nil, objectNotFound("", resourceNamespaces, name)
	}

	patched, err := patchTyped(req, cur)
	if err != nil {
		return nil, err
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if err := updateMismatch(patched.Name, "", name, ""); err != nil {
		return nil, err
	}

	patched.ResourceVersion = s.rvForLocked(req)
	// Server-owned metadata: a merge-patch nulling deletionTimestamp (RFC 7396)
	// must not resurrect a Terminating namespace, so carry it (and uid/creation)
	// forward, mirroring updateNamespace.
	patched.DeletionTimestamp = cur.DeletionTimestamp
	patched.UID = cur.UID
	patched.CreationTimestamp = cur.CreationTimestamp

	if err := newFinalizersError("", "Namespace", cur, patched); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: patched.DeepCopy()}, nil
	}

	// A patch removing the last finalizer from a Terminating namespace completes
	// the delete (patch inherits cur's deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		s.deleteNamespaceLocked(patched)

		return &Result{Object: patched.DeepCopy()}, nil
	}

	s.namespaces[name] = patched
	s.wNamespaces.publish(EventModified, "", *patched.DeepCopy())

	return &Result{Object: patched.DeepCopy()}, nil
}

// systemNamespaces are the namespaces the NamespaceLifecycle admission
// controller refuses to delete.
var systemNamespaces = []string{"default", "kube-system", "kube-public"}

func (s *ClusterState) deleteNamespace(req *Request, name string) (*Result, error) {
	// As in Kubernetes, the system namespaces may not be deleted: 403
	// Forbidden, before anything is looked up or changed.
	if slices.Contains(systemNamespaces, name) {
		return nil, cerrors.NewReason(cerrors.PermissionDenied,
			string(metav1.StatusReasonForbidden),
			"this namespace may not be deleted")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ns, ok := s.namespaces[name]
	if !ok {
		return nil, objectNotFound("", resourceNamespaces, name)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, kindNamespace, ns); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: ns.DeepCopy()}, nil
	}

	// Finalizer-gated deletion: a namespace with finalizers goes Terminating and
	// is only removed once the last finalizer is dropped via update/patch.
	if s.markForDeletion(&ns.ObjectMeta) {
		ns.ResourceVersion = s.nextClusterRVLocked()
		s.wNamespaces.publish(EventModified, "", *ns.DeepCopy())

		return &Result{Object: ns.DeepCopy()}, nil
	}

	s.deleteNamespaceLocked(ns)

	return &Result{Object: ns.DeepCopy()}, nil
}

// deleteNamespaceLocked removes a namespace and cascades to every namespaced
// resource keyed under it. Each helper publishes a DELETED event so Watch
// subscribers see the cascade alongside the namespace going away. Callers hold
// s.mu.
func (s *ClusterState) deleteNamespaceLocked(ns *corev1.Namespace) {
	name := ns.Name

	delete(s.namespaces, name)
	s.wNamespaces.publish(EventDeleted, "", *ns.DeepCopy())
	s.removeProjectLocked(name)

	prefix := name + "/"
	cascadeDeleteWithEvents(s, s.configMaps, prefix, name, s.wConfigMaps)
	cascadeDeleteWithEvents(s, s.pods, prefix, name, s.wPods)
	cascadeDeleteWithEvents(s, s.secrets, prefix, name, s.wSecrets)
	cascadeDeleteWithEvents(s, s.serviceAccounts, prefix, name, s.wServiceAccounts)
	cascadeDeleteWithEvents(s, s.services, prefix, name, s.wServices)
	cascadeDeleteWithEvents(s, s.deployments, prefix, name, s.wDeployments)
	cascadeDeleteWithEvents(s, s.endpoints, prefix, name, s.wEndpoints)

	// The typed maps above hold only 7 built-in kinds. Registry-backed namespaced
	// objects (PVCs, StatefulSets, Ingresses, custom resources, …) live in
	// s.reg.stores and were previously leaked on namespace delete. Sweep them too
	// so a namespace delete removes everything inside it, matching real k8s.
	s.cascadeRegistryStoresLocked(name)
}

// cascadeRegistryStoresLocked deletes every registry-backed namespaced object in
// the named namespace, mirroring the typed cascade above (finalizer-gated:
// finalizer-bearing objects go Terminating and the rest are removed with a DELETED
// event). Cluster-scoped registry objects (PVs, Nodes, CRDs) carry an empty
// namespace and never match. Callers hold s.mu, and the set of stores only changes
// under s.mu, so ranging s.reg.stores directly is safe (see collectGarbageLocked).
func (s *ClusterState) cascadeRegistryStoresLocked(namespace string) {
	prefix := namespace + "/"

	for _, st := range s.reg.stores {
		for key, obj := range st.items {
			if !strings.HasPrefix(key, prefix) || obj.GetNamespace() != namespace {
				continue
			}

			if s.markForDeletionUnstructured(obj) {
				s.stampRegistryRVLocked(obj)
				st.watch.publish(EventModified, namespace, *obj.DeepCopy())

				continue
			}

			s.stampRegistryRVLocked(obj)
			delete(st.items, key)
			st.watch.publish(EventDeleted, namespace, *obj.DeepCopy())
		}
	}
}

// deepCopier constrains the element type of a per-resource map: it must be
// a pointer whose underlying type has the upstream Kubernetes-codegen
// DeepCopy() *V method and the metav1.Object metadata accessors. Every
// corev1/appsv1 type we store satisfies this, so cascadeDeleteWithEvents can
// publish its own copy of every event (instead of aliasing the stored object's
// inner maps to all subscribers) and honor per-child finalizers.
type deepCopier[V any] interface {
	*V
	metav1.Object
	DeepCopy() *V
}

// cascadeDeleteWithEvents removes (or, for finalizer-bearing children, marks
// Terminating) every entry in m whose key starts with prefix. A child carrying
// finalizers is not hard-deleted: it gets a deletionTimestamp and a MODIFIED
// event, matching a normal finalizer-gated delete, and is only reaped once its
// finalizers drain. Finalizer-free children are deleted and get a DELETED event.
// Each event ships a freshly DeepCopy()'d value so subscribers see their own
// independent copy of the inner maps/slices.
func cascadeDeleteWithEvents[V any, P deepCopier[V]](s *ClusterState, m map[string]P, prefix, ns string, b *broadcaster) {
	for k, v := range m {
		if !strings.HasPrefix(k, prefix) {
			continue
		}

		if len(v.GetFinalizers()) > 0 {
			if v.GetDeletionTimestamp() == nil {
				t := s.now()
				v.SetDeletionTimestamp(&t)
			}

			v.SetResourceVersion(s.nextClusterRVLocked())
			b.publish(EventModified, ns, *v.DeepCopy())

			continue
		}

		b.publish(EventDeleted, ns, *v.DeepCopy())
		delete(m, k)
	}
}

// newNamespaceObject builds a fresh Namespace with the implicit fields a
// real apiserver fills in on creation (UID, creationTimestamp, status).
func (s *ClusterState) newNamespaceObject(name string) *corev1.Namespace {
	return &corev1.Namespace{
		TypeMeta: metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			UID:               types.UID(newUID()),
			CreationTimestamp: s.now(),
			ResourceVersion:   s.nextClusterRVLocked(),
		},
		Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
	}
}
