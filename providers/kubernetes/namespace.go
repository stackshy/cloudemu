package kubernetes

import (
	"net/http"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// serveNamespaces dispatches /api/v1/namespaces[/name] requests. Namespaces
// are cluster-scoped, so route.Namespace is always empty here.
func (s *ClusterState) serveNamespaces(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup != "" || route.APIVersion != apiVersionV1 {
		k8sstatus.WriteNotFound(w, "k8s api: namespaces are only served at /api/v1")

		return
	}

	if route.Name == "" {
		s.serveNamespaceCollection(w, r)

		return
	}

	s.serveNamespaceItem(w, r, route.Name)
}

func (s *ClusterState) serveNamespaceCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchNamespaces(w, r)

			return
		}

		s.listNamespaces(w, r)
	case http.MethodPost:
		s.createNamespace(w, r)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: namespaces collection: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) serveNamespaceItem(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodGet:
		s.getNamespace(w, r, name)
	case http.MethodPut:
		s.updateNamespace(w, r, name)
	case http.MethodPatch:
		s.patchNamespace(w, r, name)
	case http.MethodDelete:
		s.deleteNamespace(w, r, name)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: namespace item: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) watchNamespaces(w http.ResponseWriter, r *http.Request) {
	serveWatch(s, w, r, s.wNamespaces, "", "v1", "Namespace",
		s.collectNamespacesLocked)
}

// collectNamespacesLocked snapshots all namespaces. Callers hold s.mu.
func (s *ClusterState) collectNamespacesLocked() []corev1.Namespace {
	items := make([]corev1.Namespace, 0, len(s.namespaces))
	for _, n := range s.namespaces {
		items = append(items, *n.DeepCopy())
	}

	return items
}

func (s *ClusterState) createNamespace(w http.ResponseWriter, r *http.Request) {
	var in corev1.Namespace
	if !readJSON(w, r, &in) {
		return
	}

	if in.Name == "" {
		k8sstatus.WriteBadRequest(w, "k8s api: namespace: metadata.name is required")

		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.namespaces[in.Name]; ok {
		k8sstatus.WriteAlreadyExists(w, "k8s api: namespace already exists: "+in.Name)

		return
	}

	ns := s.newNamespaceObject(in.Name)
	ns.Labels = in.Labels
	ns.Annotations = in.Annotations

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusCreated, ns)

		return
	}

	s.namespaces[in.Name] = ns

	// Real apiserver auto-creates a "default" ServiceAccount in every new
	// namespace. Mirror that so `kubectl --namespace=<new>` finds an SA.
	sa := s.newServiceAccountObject(in.Name, "default")
	s.serviceAccounts[serviceAccountKey(in.Name, "default")] = sa

	s.wNamespaces.publish(EventAdded, "", *ns.DeepCopy())
	s.wServiceAccounts.publish(EventAdded, in.Name, *sa.DeepCopy())
	s.syncProjectLocked(in.Name)

	k8sstatus.WriteJSON(w, http.StatusCreated, ns)
}

func (s *ClusterState) listNamespaces(w http.ResponseWriter, r *http.Request) {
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

	items, cont, ok := listPage(s, items, w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.NamespaceList{
		TypeMeta: metav1.TypeMeta{Kind: "NamespaceList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) getNamespace(w http.ResponseWriter, r *http.Request, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ns, ok := s.namespaces[name]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+name)

		return
	}

	s.writeObject(w, r, ns.DeepCopy())
}

func (s *ClusterState) updateNamespace(w http.ResponseWriter, r *http.Request, name string) {
	var in corev1.Namespace
	if !readJSON(w, r, &in) {
		return
	}

	// The body must carry exactly the URL's name (upstream checkName).
	if rejectUpdateMismatch(w, in.Name, "", name, "") {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.namespaces[name]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+name)

		return
	}

	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForRequestLocked(r)
	in.TypeMeta = cur.TypeMeta
	// deletionTimestamp is server-owned: carry it forward so a finalizer-removing
	// PUT can't resurrect a Terminating namespace.
	in.DeletionTimestamp = cur.DeletionTimestamp

	if in.Status.Phase == "" {
		in.Status.Phase = corev1.NamespaceActive
	}

	if rejectNewFinalizers(w, "", "Namespace", cur, &in) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, &in)

		return
	}

	// Last finalizer removed on a Terminating namespace → complete the delete.
	if finalizersDrained(&in.ObjectMeta) {
		s.deleteNamespaceLocked(&in)
		k8sstatus.WriteJSON(w, http.StatusOK, &in)

		return
	}

	s.namespaces[name] = &in
	s.wNamespaces.publish(EventModified, "", *in.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, &in)
}

func (s *ClusterState) patchNamespace(w http.ResponseWriter, r *http.Request, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.namespaces[name]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+name)

		return
	}

	patched, ok := applyJSONPatch(w, r, cur)
	if !ok {
		return
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if rejectUpdateMismatch(w, patched.Name, "", name, "") {
		return
	}

	patched.ResourceVersion = s.rvForRequestLocked(r)
	// Server-owned metadata: a merge-patch nulling deletionTimestamp (RFC 7396)
	// must not resurrect a Terminating namespace, so carry it (and uid/creation)
	// forward, mirroring updateNamespace.
	patched.DeletionTimestamp = cur.DeletionTimestamp
	patched.UID = cur.UID
	patched.CreationTimestamp = cur.CreationTimestamp

	if rejectNewFinalizers(w, "", "Namespace", cur, patched) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	// A patch removing the last finalizer from a Terminating namespace completes
	// the delete (patch inherits cur's deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		s.deleteNamespaceLocked(patched)
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	s.namespaces[name] = patched
	s.wNamespaces.publish(EventModified, "", *patched.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, patched)
}

func (s *ClusterState) deleteNamespace(w http.ResponseWriter, r *http.Request, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ns, ok := s.namespaces[name]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+name)

		return
	}

	if !checkPreconditions(w, r, kindNamespace, ns) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, ns.DeepCopy())

		return
	}

	// Finalizer-gated deletion: a namespace with finalizers goes Terminating and
	// is only removed once the last finalizer is dropped via update/patch.
	if s.markForDeletion(&ns.ObjectMeta) {
		ns.ResourceVersion = s.nextClusterRVLocked()
		s.wNamespaces.publish(EventModified, "", *ns.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, ns.DeepCopy())

		return
	}

	s.deleteNamespaceLocked(ns)
	k8sstatus.WriteJSON(w, http.StatusOK, ns.DeepCopy())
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
