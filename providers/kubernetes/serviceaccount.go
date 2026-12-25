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

// serveServiceAccounts dispatches /api/v1/{namespaces/{ns}/serviceaccounts|
// serviceaccounts} requests.
//
// Per-resource files share the dispatch shape on purpose; each resource keeps
// its quirks (Service ClusterIP, Secret StringData merge) close to its type.
//
//nolint:dupl // see comment above.
func (s *ClusterState) serveServiceAccounts(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup != "" || route.APIVersion != apiVersionV1 {
		k8sstatus.WriteNotFound(w, "k8s api: serviceaccounts are only served at /api/v1")

		return
	}

	if route.Namespace == "" {
		if r.Method != http.MethodGet {
			k8sstatus.WriteMethodNotAllowed(w, "k8s api: serviceaccounts cluster-wide: method not allowed: "+r.Method)

			return
		}

		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchServiceAccounts(w, r, "")

			return
		}

		s.listServiceAccountsAllNamespaces(w, r)

		return
	}

	if !s.namespaceExists(route.Namespace) {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+route.Namespace)

		return
	}

	if route.Name == "" {
		s.serveServiceAccountCollection(w, r, route.Namespace)

		return
	}

	s.serveServiceAccountItem(w, r, route.Namespace, route.Name)
}

func (s *ClusterState) serveServiceAccountCollection(w http.ResponseWriter, r *http.Request, namespace string) {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchServiceAccounts(w, r, namespace)

			return
		}

		s.listServiceAccounts(w, r, namespace)
	case http.MethodPost:
		s.createServiceAccount(w, r, namespace)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: serviceaccounts collection: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) watchServiceAccounts(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wServiceAccounts, namespace, "v1", "ServiceAccount",
		func() []corev1.ServiceAccount { return s.collectServiceAccountsLocked(namespace) })
}

func (s *ClusterState) serveServiceAccountItem(w http.ResponseWriter, r *http.Request, namespace, name string) {
	switch r.Method {
	case http.MethodGet:
		s.getServiceAccount(w, r, namespace, name)
	case http.MethodPut:
		s.updateServiceAccount(w, r, namespace, name)
	case http.MethodPatch:
		s.patchServiceAccount(w, r, namespace, name)
	case http.MethodDelete:
		s.deleteServiceAccount(w, r, namespace, name)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: serviceaccount item: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) createServiceAccount(w http.ResponseWriter, r *http.Request, namespace string) {
	var in corev1.ServiceAccount
	if !readJSON(w, r, &in) {
		return
	}

	if in.Name == "" {
		k8sstatus.WriteBadRequest(w, "k8s api: serviceaccount: metadata.name is required")

		return
	}

	if rejectURLMismatch(w, "", in.Namespace, "", namespace) {
		return
	}

	in.Namespace = namespace

	key := serviceAccountKey(namespace, in.Name)

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.serviceAccounts[key]; ok {
		k8sstatus.WriteAlreadyExists(w, "k8s api: serviceaccount already exists: "+key)

		return
	}

	s.stamp(&in.ObjectMeta, r)
	in.TypeMeta = metav1.TypeMeta{Kind: "ServiceAccount", APIVersion: "v1"}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusCreated, &in)

		return
	}

	sa := in
	s.serviceAccounts[key] = &sa
	s.wServiceAccounts.publish(EventAdded, namespace, *sa.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusCreated, &sa)
}

func (s *ClusterState) listServiceAccounts(w http.ResponseWriter, r *http.Request, namespace string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectServiceAccountsLocked(namespace), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.ServiceAccountList{
		TypeMeta: metav1.TypeMeta{Kind: "ServiceAccountList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) listServiceAccountsAllNamespaces(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectServiceAccountsLocked(""), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.ServiceAccountList{
		TypeMeta: metav1.TypeMeta{Kind: "ServiceAccountList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) collectServiceAccountsLocked(namespace string) []corev1.ServiceAccount {
	keys := make([]string, 0, len(s.serviceAccounts))

	for k := range s.serviceAccounts {
		if namespace == "" || strings.HasPrefix(k, namespace+"/") {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	items := make([]corev1.ServiceAccount, 0, len(keys))
	for _, k := range keys {
		items = append(items, *s.serviceAccounts[k].DeepCopy())
	}

	return items
}

func (s *ClusterState) getServiceAccount(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sa, ok := s.serviceAccounts[serviceAccountKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: serviceaccount not found: "+namespace+"/"+name)

		return
	}

	s.writeObject(w, r, sa.DeepCopy())
}

func (s *ClusterState) updateServiceAccount(w http.ResponseWriter, r *http.Request, namespace, name string) {
	var in corev1.ServiceAccount
	if !readJSON(w, r, &in) {
		return
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if rejectUpdateMismatch(w, in.Name, in.Namespace, name, namespace) {
		return
	}

	key := serviceAccountKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.serviceAccounts[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: serviceaccount not found: "+key)

		return
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForRequestLocked(r)
	in.TypeMeta = cur.TypeMeta
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if rejectNewFinalizers(w, "", "ServiceAccount", cur, &in) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, &in)

		return
	}

	sa := in
	if finalizersDrained(&sa.ObjectMeta) {
		delete(s.serviceAccounts, key)
		s.wServiceAccounts.publish(EventDeleted, namespace, *sa.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, &sa)

		return
	}

	s.serviceAccounts[key] = &sa
	s.wServiceAccounts.publish(EventModified, namespace, *sa.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, &sa)
}

// Patch flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
func (s *ClusterState) patchServiceAccount(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := serviceAccountKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.serviceAccounts[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: serviceaccount not found: "+key)

		return
	}

	patched, ok := applyJSONPatch(w, r, cur)
	if !ok {
		return
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if rejectUpdateMismatch(w, patched.Name, patched.Namespace, name, namespace) {
		return
	}

	patched.ResourceVersion = s.rvForRequestLocked(r)
	patched.DeletionTimestamp, patched.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if rejectNewFinalizers(w, "", "ServiceAccount", cur, patched) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.serviceAccounts, key)
		s.wServiceAccounts.publish(EventDeleted, namespace, *patched.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	s.serviceAccounts[key] = patched
	s.wServiceAccounts.publish(EventModified, namespace, *patched.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, patched)
}

func (s *ClusterState) deleteServiceAccount(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := serviceAccountKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	sa, ok := s.serviceAccounts[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: serviceaccount not found: "+key)

		return
	}

	if !checkPreconditions(w, r, "ServiceAccount", sa) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, sa.DeepCopy())

		return
	}

	s.applyPropagationLocked(r, "", "ServiceAccount", sa)

	if s.markForDeletion(&sa.ObjectMeta) {
		sa.ResourceVersion = s.nextClusterRVLocked()
		s.wServiceAccounts.publish(EventModified, namespace, *sa.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, sa.DeepCopy())

		return
	}

	delete(s.serviceAccounts, key)
	s.wServiceAccounts.publish(EventDeleted, namespace, *sa.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, sa.DeepCopy())
}

func serviceAccountKey(namespace, name string) string {
	return namespace + "/" + name
}

// newServiceAccountObject builds a fresh ServiceAccount with the implicit
// fields a real apiserver fills in on create. Token Secrets used to be
// auto-created here (pre-1.24); Wave 2 follows current behavior and leaves
// .secrets empty.
func (s *ClusterState) newServiceAccountObject(namespace, name string) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{
		TypeMeta: metav1.TypeMeta{Kind: "ServiceAccount", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         namespace,
			UID:               types.UID(newUID()),
			CreationTimestamp: s.now(),
			ResourceVersion:   s.nextClusterRVLocked(),
		},
	}
}
