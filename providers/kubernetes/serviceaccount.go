package kubernetes

import (
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// doServiceAccounts serves /api/v1/{namespaces/{ns}/serviceaccounts|
// serviceaccounts}.
func (s *ClusterState) doServiceAccounts(req *Request) (*Result, error) {
	return s.doNamespaced(req, &namespacedKind{
		plural: resourceServiceAccounts, item: "serviceaccount item",
		list: s.listServiceAccounts, create: s.createServiceAccount, get: s.getServiceAccount,
		update: s.updateServiceAccount, patch: s.patchServiceAccount, del: s.deleteServiceAccount,
	})
}

func (s *ClusterState) createServiceAccount(req *Request, namespace string) (*Result, error) {
	var in corev1.ServiceAccount
	if err := DecodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	if in.Name == "" {
		return nil, badRequest("k8s api: serviceaccount: metadata.name is required")
	}

	if err := urlMismatch("", in.Namespace, "", namespace); err != nil {
		return nil, err
	}

	in.Namespace = namespace

	key := serviceAccountKey(namespace, in.Name)

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.serviceAccounts[key]; ok {
		return nil, alreadyExists("k8s api: serviceaccount already exists: " + key)
	}

	s.stamp(&in.ObjectMeta, req)
	in.TypeMeta = metav1.TypeMeta{Kind: "ServiceAccount", APIVersion: "v1"}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy(), Created: true}, nil
	}

	sa := in
	s.serviceAccounts[key] = &sa
	s.wServiceAccounts.publish(EventAdded, namespace, *sa.DeepCopy())

	return &Result{Object: sa.DeepCopy(), Created: true}, nil
}

func (s *ClusterState) listServiceAccounts(req *Request, namespace string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, err := typedPage(s, s.collectServiceAccountsLocked(namespace), req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&corev1.ServiceAccountList{
		TypeMeta: metav1.TypeMeta{Kind: "ServiceAccountList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}, req), nil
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

func (s *ClusterState) getServiceAccount(req *Request, namespace, name string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	sa, ok := s.serviceAccounts[serviceAccountKey(namespace, name)]
	if !ok {
		return nil, notFound("k8s api: serviceaccount not found: " + namespace + "/" + name)
	}

	return s.typedObject(sa.DeepCopy(), req), nil
}

func (s *ClusterState) updateServiceAccount(req *Request, namespace, name string) (*Result, error) {
	var in corev1.ServiceAccount
	if err := DecodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if err := updateMismatch(in.Name, in.Namespace, name, namespace); err != nil {
		return nil, err
	}

	key := serviceAccountKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.serviceAccounts[key]
	if !ok {
		return nil, notFound("k8s api: serviceaccount not found: " + key)
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForLocked(req)
	in.TypeMeta = cur.TypeMeta
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if err := newFinalizersError("", "ServiceAccount", cur, &in); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy()}, nil
	}

	sa := in
	if finalizersDrained(&sa.ObjectMeta) {
		delete(s.serviceAccounts, key)
		s.wServiceAccounts.publish(EventDeleted, namespace, *sa.DeepCopy())

		return &Result{Object: sa.DeepCopy()}, nil
	}

	s.serviceAccounts[key] = &sa
	s.wServiceAccounts.publish(EventModified, namespace, *sa.DeepCopy())

	return &Result{Object: sa.DeepCopy()}, nil
}

// Patch flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
func (s *ClusterState) patchServiceAccount(req *Request, namespace, name string) (*Result, error) {
	key := serviceAccountKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.serviceAccounts[key]
	if !ok {
		return nil, notFound("k8s api: serviceaccount not found: " + key)
	}

	patched, err := patchTyped(req, cur)
	if err != nil {
		return nil, err
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if err := updateMismatch(patched.Name, patched.Namespace, name, namespace); err != nil {
		return nil, err
	}

	patched.ResourceVersion = s.rvForLocked(req)
	patched.DeletionTimestamp, patched.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if err := newFinalizersError("", "ServiceAccount", cur, patched); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: patched.DeepCopy()}, nil
	}

	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.serviceAccounts, key)
		s.wServiceAccounts.publish(EventDeleted, namespace, *patched.DeepCopy())

		return &Result{Object: patched.DeepCopy()}, nil
	}

	s.serviceAccounts[key] = patched
	s.wServiceAccounts.publish(EventModified, namespace, *patched.DeepCopy())

	return &Result{Object: patched.DeepCopy()}, nil
}

// Delete flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
//
//nolint:dupl // see comment above.
func (s *ClusterState) deleteServiceAccount(req *Request, namespace, name string) (*Result, error) {
	key := serviceAccountKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	sa, ok := s.serviceAccounts[key]
	if !ok {
		return nil, notFound("k8s api: serviceaccount not found: " + key)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, "ServiceAccount", sa); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: sa.DeepCopy()}, nil
	}

	s.propagateLocked(&req.Options.Delete, "", "ServiceAccount", sa)

	if s.markForDeletion(&sa.ObjectMeta) {
		sa.ResourceVersion = s.nextClusterRVLocked()
		s.wServiceAccounts.publish(EventModified, namespace, *sa.DeepCopy())

		return &Result{Object: sa.DeepCopy()}, nil
	}

	delete(s.serviceAccounts, key)
	s.wServiceAccounts.publish(EventDeleted, namespace, *sa.DeepCopy())

	return &Result{Object: sa.DeepCopy()}, nil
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
