package kubernetes

import (
	"maps"
	"slices"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// doConfigMaps serves /api/v1/{namespaces/{ns}/configmaps|configmaps}.
func (s *ClusterState) doConfigMaps(req *Request) (*Result, error) {
	return s.doNamespaced(req, &namespacedKind{
		plural: resourceConfigMaps, item: "configmap item",
		list: s.listConfigMaps, create: s.createConfigMap, get: s.getConfigMap,
		update: s.updateConfigMap, patch: s.patchConfigMap, del: s.deleteConfigMap,
	})
}

func (s *ClusterState) createConfigMap(req *Request, namespace string) (*Result, error) {
	var in corev1.ConfigMap
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.createConfigMapLocked(req, namespace, &in)
}

// createConfigMapLocked persists a new ConfigMap. The caller holds s.mu. It is
// shared by the POST create path and server-side apply-create (an apply to a
// name that doesn't exist yet), which passes an object already carrying its
// Apply managedFields entry.
func (s *ClusterState) createConfigMapLocked(req *Request, namespace string, in *corev1.ConfigMap) (*Result, error) {
	if in.Name == "" {
		return nil, badRequest("configmap: metadata.name is required")
	}

	// A body namespace must match the URL (upstream rest.BeforeCreate).
	if err := urlMismatch("", in.Namespace, "", namespace); err != nil {
		return nil, err
	}

	in.Namespace = namespace

	if err := invalidFields(kindConfigMap, kindConfigMap, in.Name, configMapKeyErrors(in)); err != nil {
		return nil, err
	}

	key := configMapKey(namespace, in.Name)

	if _, ok := s.configMaps[key]; ok {
		return nil, objectAlreadyExists("", resourceConfigMaps, in.Name)
	}

	s.stamp(&in.ObjectMeta, req)
	in.TypeMeta = metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy(), Created: true}, nil
	}

	cm := *in
	s.configMaps[key] = &cm
	s.wConfigMaps.publish(EventAdded, namespace, *cm.DeepCopy())

	return &Result{Object: cm.DeepCopy(), Created: true}, nil
}

func (s *ClusterState) listConfigMaps(req *Request, namespace string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, err := typedPage(s, s.collectConfigMapsLocked(namespace), req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&corev1.ConfigMapList{
		TypeMeta: metav1.TypeMeta{Kind: "ConfigMapList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}), nil
}

func (s *ClusterState) collectConfigMapsLocked(namespace string) []corev1.ConfigMap {
	keys := make([]string, 0, len(s.configMaps))

	for k := range s.configMaps {
		if namespace == "" || strings.HasPrefix(k, namespace+"/") {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	items := make([]corev1.ConfigMap, 0, len(keys))
	for _, k := range keys {
		// DeepCopy so callers can't reach back into our stored Data map via
		// the returned ConfigMap.
		items = append(items, *s.configMaps[k].DeepCopy())
	}

	return items
}

func (s *ClusterState) getConfigMap(_ *Request, namespace, name string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cm, ok := s.configMaps[configMapKey(namespace, name)]
	if !ok {
		return nil, objectNotFound("", resourceConfigMaps, name)
	}

	return typedObject(cm.DeepCopy()), nil
}

func (s *ClusterState) updateConfigMap(req *Request, namespace, name string) (*Result, error) {
	var in corev1.ConfigMap
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if err := updateMismatch(in.Name, in.Namespace, name, namespace); err != nil {
		return nil, err
	}

	key := configMapKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.configMaps[key]
	if !ok {
		return nil, objectNotFound("", resourceConfigMaps, name)
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForLocked(req)
	in.TypeMeta = cur.TypeMeta
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if err := newFinalizersError("", "ConfigMap", cur, &in); err != nil {
		return nil, err
	}

	if err := configMapUpdateError(cur, &in); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy()}, nil
	}

	cm := in
	if finalizersDrained(&cm.ObjectMeta) {
		delete(s.configMaps, key)
		s.wConfigMaps.publish(EventDeleted, namespace, *cm.DeepCopy())
	} else {
		s.configMaps[key] = &cm
		s.wConfigMaps.publish(EventModified, namespace, *cm.DeepCopy())
	}

	return &Result{Object: cm.DeepCopy()}, nil
}

// Patch flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
//
//nolint:dupl // see comment above.
func (s *ClusterState) patchConfigMap(req *Request, namespace, name string) (*Result, error) {
	key := configMapKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.configMaps[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if req.PatchType == contentTypeApplyPatch {
			in, err := applyTypedObject(s, req, apiVersionV1,
				&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if err != nil {
				return nil, err
			}

			in.Name = name

			return s.createConfigMapLocked(req, namespace, in)
		}

		return nil, objectNotFound("", resourceConfigMaps, name)
	}

	patched, err := applyOrPatch(s, req, apiVersionV1, cur)
	if err != nil {
		return nil, err
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if err := updateMismatch(patched.Name, patched.Namespace, name, namespace); err != nil {
		return nil, err
	}

	patched.ResourceVersion = s.rvForLocked(req)

	if err := newFinalizersError("", "ConfigMap", cur, patched); err != nil {
		return nil, err
	}

	if err := configMapUpdateError(cur, patched); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: patched.DeepCopy()}, nil
	}

	// A patch that drops the last finalizer from a Terminating object completes
	// the delete (the patch was merged onto cur, so it inherits deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.configMaps, key)
		s.wConfigMaps.publish(EventDeleted, namespace, *patched.DeepCopy())

		return &Result{Object: patched.DeepCopy()}, nil
	}

	s.configMaps[key] = patched
	s.wConfigMaps.publish(EventModified, namespace, *patched.DeepCopy())

	return &Result{Object: patched.DeepCopy()}, nil
}

// Delete flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
//
//nolint:dupl // see comment above.
func (s *ClusterState) deleteConfigMap(req *Request, namespace, name string) (*Result, error) {
	key := configMapKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cm, ok := s.configMaps[key]
	if !ok {
		return nil, objectNotFound("", resourceConfigMaps, name)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, "ConfigMap", cm); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: cm.DeepCopy()}, nil
	}

	// Finalizer-gated deletion: a ConfigMap with finalizers goes Terminating and
	// is removed only when the last finalizer is dropped via update/patch.
	s.propagateLocked(&req.Options.Delete, "", "ConfigMap", cm)

	if s.markForDeletion(&cm.ObjectMeta) {
		cm.ResourceVersion = s.nextClusterRVLocked()
		s.wConfigMaps.publish(EventModified, namespace, *cm.DeepCopy())

		return &Result{Object: cm.DeepCopy()}, nil
	}

	delete(s.configMaps, key)
	s.wConfigMaps.publish(EventDeleted, namespace, *cm.DeepCopy())

	return &Result{Object: cm.DeepCopy()}, nil
}

func (s *ClusterState) namespaceExists(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, ok := s.namespaces[name]

	return ok
}

// configMapUpdateError checks what may change in an update, and then the key names.
func configMapUpdateError(cur, next *corev1.ConfigMap) error {
	if err := configMapImmutableError(cur, next); err != nil {
		return err
	}

	return invalidFields(kindConfigMap, kindConfigMap, next.Name, configMapKeyErrors(next))
}

func configMapKeyErrors(cm *corev1.ConfigMap) field.ErrorList {
	return append(dataKeyErrors("data", cm.Data), dataKeyErrors("binaryData", cm.BinaryData)...)
}

// dataKeyErrors checks the key names of a ConfigMap or a Secret.
func dataKeyErrors[V any](name string, data map[string]V) field.ErrorList {
	var errs field.ErrorList

	for _, key := range slices.Sorted(maps.Keys(data)) {
		for _, msg := range validation.IsConfigMapKey(key) {
			errs = append(errs, field.Invalid(field.NewPath(name).Key(key), key, msg))
		}
	}

	return errs
}

func configMapKey(namespace, name string) string {
	return namespace + "/" + name
}

// stamp fills in the implicit fields a real apiserver writes on Create:
// UID, creationTimestamp (from the cluster clock), resourceVersion. The
// resourceVersion is peeked (not consumed) for a server dry-run so the create
// echo has no side effect on the cluster counter.
func (s *ClusterState) stamp(om *metav1.ObjectMeta, req *Request) {
	om.UID = req.newObjectUID()
	om.CreationTimestamp = s.now()
	om.ResourceVersion = s.rvForLocked(req)
}
