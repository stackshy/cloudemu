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

// serveConfigMaps dispatches /api/v1/{namespaces/{ns}/configmaps|configmaps}
// requests.
//
// Per-resource files share the dispatch shape on purpose; each resource keeps
// its quirks (Service ClusterIP, Secret StringData merge) close to its type.
//
//nolint:dupl // see comment above.
func (s *ClusterState) serveConfigMaps(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup != "" || route.APIVersion != apiVersionV1 {
		k8sstatus.WriteNotFound(w, "k8s api: configmaps are only served at /api/v1")

		return
	}

	if route.Namespace == "" {
		// All-namespaces collection: only GET is meaningful.
		if r.Method != http.MethodGet {
			k8sstatus.WriteMethodNotAllowed(w, "k8s api: configmaps cluster-wide: method not allowed: "+r.Method)

			return
		}

		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchConfigMaps(w, r, "")

			return
		}

		s.listConfigMapsAllNamespaces(w, r)

		return
	}

	if !s.namespaceExists(route.Namespace) {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+route.Namespace)

		return
	}

	if route.Name == "" {
		s.serveConfigMapCollection(w, r, route.Namespace)

		return
	}

	s.serveConfigMapItem(w, r, route.Namespace, route.Name)
}

func (s *ClusterState) serveConfigMapCollection(w http.ResponseWriter, r *http.Request, namespace string) {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchConfigMaps(w, r, namespace)

			return
		}

		s.listConfigMaps(w, r, namespace)
	case http.MethodPost:
		s.createConfigMap(w, r, namespace)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: configmaps collection: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) watchConfigMaps(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wConfigMaps, namespace, "v1", "ConfigMap",
		func() []corev1.ConfigMap { return s.collectConfigMapsLocked(namespace) })
}

func (s *ClusterState) serveConfigMapItem(w http.ResponseWriter, r *http.Request, namespace, name string) {
	switch r.Method {
	case http.MethodGet:
		s.getConfigMap(w, r, namespace, name)
	case http.MethodPut:
		s.updateConfigMap(w, r, namespace, name)
	case http.MethodPatch:
		s.patchConfigMap(w, r, namespace, name)
	case http.MethodDelete:
		s.deleteConfigMap(w, r, namespace, name)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: configmap item: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) createConfigMap(w http.ResponseWriter, r *http.Request, namespace string) {
	var in corev1.ConfigMap
	if !readJSON(w, r, &in) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.createConfigMapLocked(w, r, namespace, &in)
}

// createConfigMapLocked persists a new ConfigMap. The caller holds s.mu. It is
// shared by the POST create path and server-side apply-create (an apply to a
// name that doesn't exist yet), which passes an object already carrying its
// Apply managedFields entry.
func (s *ClusterState) createConfigMapLocked(w http.ResponseWriter, r *http.Request, namespace string, in *corev1.ConfigMap) {
	if in.Name == "" {
		k8sstatus.WriteBadRequest(w, "k8s api: configmap: metadata.name is required")

		return
	}

	// A body namespace must match the URL (upstream rest.BeforeCreate).
	if rejectURLMismatch(w, "", in.Namespace, "", namespace) {
		return
	}

	in.Namespace = namespace

	key := configMapKey(namespace, in.Name)

	if _, ok := s.configMaps[key]; ok {
		k8sstatus.WriteAlreadyExists(w, "k8s api: configmap already exists: "+key)

		return
	}

	s.stamp(&in.ObjectMeta, r)
	in.TypeMeta = metav1.TypeMeta{Kind: "ConfigMap", APIVersion: "v1"}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusCreated, in)

		return
	}

	cm := *in
	s.configMaps[key] = &cm
	s.wConfigMaps.publish(EventAdded, namespace, *cm.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusCreated, &cm)
}

func (s *ClusterState) listConfigMaps(w http.ResponseWriter, r *http.Request, namespace string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectConfigMapsLocked(namespace), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.ConfigMapList{
		TypeMeta: metav1.TypeMeta{Kind: "ConfigMapList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) listConfigMapsAllNamespaces(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectConfigMapsLocked(""), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.ConfigMapList{
		TypeMeta: metav1.TypeMeta{Kind: "ConfigMapList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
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

func (s *ClusterState) getConfigMap(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cm, ok := s.configMaps[configMapKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: configmap not found: "+namespace+"/"+name)

		return
	}

	s.writeObject(w, r, cm.DeepCopy())
}

func (s *ClusterState) updateConfigMap(w http.ResponseWriter, r *http.Request, namespace, name string) {
	var in corev1.ConfigMap
	if !readJSON(w, r, &in) {
		return
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if rejectUpdateMismatch(w, in.Name, in.Namespace, name, namespace) {
		return
	}

	key := configMapKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.configMaps[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: configmap not found: "+key)

		return
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForRequestLocked(r)
	in.TypeMeta = cur.TypeMeta
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	if rejectNewFinalizers(w, "", "ConfigMap", cur, &in) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, &in)

		return
	}

	cm := in
	if finalizersDrained(&cm.ObjectMeta) {
		delete(s.configMaps, key)
		s.wConfigMaps.publish(EventDeleted, namespace, *cm.DeepCopy())
	} else {
		s.configMaps[key] = &cm
		s.wConfigMaps.publish(EventModified, namespace, *cm.DeepCopy())
	}

	k8sstatus.WriteJSON(w, http.StatusOK, &cm)
}

// Patch flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
//
//nolint:dupl // see comment above.
func (s *ClusterState) patchConfigMap(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := configMapKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.configMaps[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if r.Header.Get("Content-Type") == contentTypeApplyPatch {
			in, aok := serverSideApplyTyped(s, w, r, apiVersionV1,
				&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if !aok {
				return
			}

			in.Name = name
			s.createConfigMapLocked(w, r, namespace, in)

			return
		}

		k8sstatus.WriteNotFound(w, "k8s api: configmap not found: "+key)

		return
	}

	patched, ok := applyOrPatchTyped(s, w, r, apiVersionV1, cur)
	if !ok {
		return
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if rejectUpdateMismatch(w, patched.Name, patched.Namespace, name, namespace) {
		return
	}

	patched.ResourceVersion = s.rvForRequestLocked(r)

	if rejectNewFinalizers(w, "", "ConfigMap", cur, patched) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	// A patch that drops the last finalizer from a Terminating object completes
	// the delete (the patch was merged onto cur, so it inherits deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.configMaps, key)
		s.wConfigMaps.publish(EventDeleted, namespace, *patched.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	s.configMaps[key] = patched
	s.wConfigMaps.publish(EventModified, namespace, *patched.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, patched)
}

func (s *ClusterState) deleteConfigMap(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := configMapKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cm, ok := s.configMaps[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: configmap not found: "+key)

		return
	}

	if !checkPreconditions(w, r, "ConfigMap", cm) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, cm.DeepCopy())

		return
	}

	// Finalizer-gated deletion: a ConfigMap with finalizers goes Terminating and
	// is removed only when the last finalizer is dropped via update/patch.
	s.applyPropagationLocked(r, "", "ConfigMap", cm)

	if s.markForDeletion(&cm.ObjectMeta) {
		cm.ResourceVersion = s.nextClusterRVLocked()
		s.wConfigMaps.publish(EventModified, namespace, *cm.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, cm.DeepCopy())

		return
	}

	delete(s.configMaps, key)
	s.wConfigMaps.publish(EventDeleted, namespace, *cm.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, cm.DeepCopy())
}

func (s *ClusterState) namespaceExists(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, ok := s.namespaces[name]

	return ok
}

func configMapKey(namespace, name string) string {
	return namespace + "/" + name
}

// stamp fills in the implicit fields a real apiserver writes on Create:
// UID, creationTimestamp (from the cluster clock), resourceVersion. The
// resourceVersion is peeked (not consumed) for a server dry-run so the create
// echo has no side effect on the cluster counter.
func (s *ClusterState) stamp(om *metav1.ObjectMeta, r *http.Request) {
	om.UID = types.UID(newUID())
	om.CreationTimestamp = s.now()
	om.ResourceVersion = s.rvForRequestLocked(r)
}
