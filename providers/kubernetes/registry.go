package kubernetes

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"sync"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// resourceDef describes a registry-backed resource kind. A generic store and
// one generic handler serve CRUD / list / watch / patch / delete / subresources
// for every registered kind, so a new kind is a registration (plus an optional
// reconcile hook) rather than a hand-written ~300-line handler file.
type resourceDef struct {
	group      string // "" for core, else "apps", "batch", "networking.k8s.io", …
	version    string // "v1", "v1beta1", …
	kind       string // "ReplicaSet"
	listKind   string // "ReplicaSetList"
	plural     string // "replicasets"
	namespaced bool
	hasStatus  bool // serves the /status subresource
	hasScale   bool // serves the /scale subresource (spec.replicas)
	// reconcile runs (under s.mu) after a successful create/update/patch to
	// materialize children and refresh status. nil = plain CRUD store.
	reconcile func(s *ClusterState, obj *unstructured.Unstructured)
	// onDelete runs (under s.mu) after a successful delete. Used by the CRD kind
	// to deregister the custom resource's store and cascade-delete its objects.
	onDelete func(s *ClusterState, obj *unstructured.Unstructured)
	// prepareCreate defaults and validates a new object before admission,
	// writing the error itself when it returns false. prepareUpdate carries
	// server-generated fields over to a replacement.
	prepareCreate func(w http.ResponseWriter, obj *unstructured.Unstructured) bool
	prepareUpdate func(cur, next *unstructured.Unstructured)
	// tableColumns, when non-nil, defines this kind's server-side Table
	// projection (the columns `kubectl get` prints). Declared next to the kind
	// in registry_defs.go so a new registry kind carries its columns with it;
	// nil falls back to the generic NAME/AGE table.
	tableColumns *tableProjector
	// selectableFields are the dot paths a CRD version declares usable in a
	// fieldSelector (spec.versions[].selectableFields).
	selectableFields []string
	// custom marks a CRD-defined kind.
	custom bool
}

func (d *resourceDef) apiVersion() string {
	if d.group == "" {
		return d.version
	}

	return d.group + "/" + d.version
}

// registryStore holds the objects of one registered kind. It is guarded by the
// owning ClusterState's mutex (the same lock the typed handlers use), so a
// reconcile hook can touch typed maps (pods, endpoints) and registry stores
// atomically.
type registryStore struct {
	def   *resourceDef
	items map[string]*unstructured.Unstructured // key: "<ns>/<name>" ("" ns for cluster-scoped)
	watch *broadcaster
}

// registry maps a group/version/plural to its store. The stores map is fixed at
// construction for built-in kinds but grows/shrinks at runtime as CRDs are
// created/deleted, so all access is guarded by mu. (Store CONTENTS, items/rv,
// remain guarded by the owning ClusterState's mutex; mu guards only the set of
// stores.)
type registry struct {
	mu     sync.RWMutex
	stores map[string]*registryStore
	// observe is set on every store's broadcaster.
	observe func(eventType string, obj any)
}

func regKey(group, version, plural string) string { return group + "/" + version + "/" + plural }

func newRegistry(defs []*resourceDef) *registry {
	r := &registry{stores: make(map[string]*registryStore, len(defs))}
	for _, d := range defs {
		r.stores[regKey(d.group, d.version, d.plural)] = &registryStore{
			def:   d,
			items: make(map[string]*unstructured.Unstructured),
			watch: newBroadcaster(),
		}
	}

	return r
}

func (r *registry) lookup(route *Route) *registryStore {
	if r == nil {
		return nil
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.stores[regKey(route.APIGroup, route.APIVersion, route.Resource)]
}

// getStore returns the store for a group/version/plural, or nil. Safe against
// concurrent CRD add/remove.
func (r *registry) getStore(group, version, plural string) *registryStore {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.stores[regKey(group, version, plural)]
}

// storeForKey returns the store registered under a composite group/version/plural
// key (regKey), or nil. Used by snapshot restore, which carries the composite key
// rather than the split components.
func (r *registry) storeForKey(key string) *registryStore {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.stores[key]
}

// addStore materializes a store for a (CRD-defined) kind if absent. Idempotent:
// re-applying a CRD keeps the existing store and its objects.
func (r *registry) addStore(d *resourceDef) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := regKey(d.group, d.version, d.plural)
	if _, ok := r.stores[key]; ok {
		return
	}

	for _, existing := range r.stores {
		if existing.def.group == d.group && existing.def.plural == d.plural && existing.def.kind == d.kind {
			r.stores[key] = &registryStore{def: d, items: existing.items, watch: existing.watch}
			return
		}
	}

	watch := newBroadcaster()
	watch.observe = r.observe
	r.stores[key] = &registryStore{def: d, items: make(map[string]*unstructured.Unstructured), watch: watch}
}

// setObserver attaches observe to the stores' broadcasters, present and future.
func (r *registry) setObserver(observe func(eventType string, obj any)) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.observe = observe
	for _, st := range r.stores {
		st.watch.observe = observe
	}
}

// removeStore drops a (CRD-defined) kind's store. Idempotent.
func (r *registry) removeStore(group, version, plural string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.stores, regKey(group, version, plural))
}

// allDefs returns every live store's resourceDef, sorted for deterministic
// discovery output. Includes both built-in and CRD-added kinds.
func (r *registry) allDefs() []*resourceDef {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]*resourceDef, 0, len(r.stores))
	for _, st := range r.stores {
		out = append(out, st.def)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].group != out[j].group {
			return out[i].group < out[j].group
		}

		if out[i].version != out[j].version {
			return out[i].version < out[j].version
		}

		return out[i].plural < out[j].plural
	})

	return out
}

func objKey(namespace, name string) string { return namespace + "/" + name }

// serveRegistry is the generic handler entry point for a registry-backed kind.
func (s *ClusterState) serveRegistry(w http.ResponseWriter, r *http.Request, route *Route, st *registryStore) {
	if route.Subresource != "" {
		s.registrySubresource(w, r, route, st)

		return
	}

	if st.def.namespaced && route.Namespace == "" {
		// Cluster-wide list/watch across namespaces (GET only).
		if r.Method != http.MethodGet {
			k8sstatus.WriteMethodNotAllowed(w, "k8s api: "+st.def.plural+" cluster-wide: method not allowed: "+r.Method)

			return
		}

		s.registryList(w, r, st, "")

		return
	}

	if st.def.namespaced && !s.namespaceExists(route.Namespace) {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+route.Namespace)

		return
	}

	if route.Name == "" {
		switch r.Method {
		case http.MethodGet:
			s.registryList(w, r, st, route.Namespace)
		case http.MethodPost:
			s.registryCreate(w, r, st, route.Namespace)
		default:
			k8sstatus.WriteMethodNotAllowed(w, "k8s api: "+st.def.plural+" collection: method not allowed: "+r.Method)
		}

		return
	}

	s.serveRegistryItem(w, r, route, st)
}

// serveRegistryItem dispatches the single-object (named) methods for a
// registry-backed kind.
func (s *ClusterState) serveRegistryItem(w http.ResponseWriter, r *http.Request, route *Route, st *registryStore) {
	switch r.Method {
	case http.MethodGet:
		s.registryGet(w, r, st, route.Namespace, route.Name)
	case http.MethodPut:
		s.registryUpdate(w, r, st, route.Namespace, route.Name)
	case http.MethodPatch:
		s.registryPatch(w, r, st, route.Namespace, route.Name)
	case http.MethodDelete:
		s.registryDelete(w, r, st, route.Namespace, route.Name)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: "+st.def.plural+" item: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) registryList(w http.ResponseWriter, r *http.Request, st *registryStore, namespace string) {
	if r.URL.Query().Get("watch") == watchQueryValue {
		sel, err := s.parseSelection(r)
		if err != nil {
			k8sstatus.WriteBadRequest(w, err.Error())

			return
		}

		initial := watchSendInitialEvents(r)
		resume := watchResume(r) && !initial

		s.mu.RLock()
		sub := st.watch.subscribe(namespace)
		items := st.snapshotLocked(namespace)
		rv := s.clusterRVLocked()
		expired := s.watchExpiredLocked(r, resume)
		s.mu.RUnlock()

		ctx, cancel := watchContext(r)
		defer cancel()

		streamWatch(ctx, w, sub, items, selectionFilter[unstructured.Unstructured](sel), watchOpts{
			apiVersion:  st.def.apiVersion(),
			resume:      resume,
			expired:     expired,
			bookmarks:   watchBookmarksEnabled(r) || initial,
			bookmarkObj: registryBookmark(st, rv, initial),
			table:       newWatchTable(s, r, st.def.kind, st.def.tableColumns),
		})

		return
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	// Filter and page before copying, so a chunked list of a large kind does
	// not deep-copy every object for every page.
	items, cont, ok := listPage(s, st.refsLocked(namespace), w, r)
	if !ok {
		return
	}

	for i := range items {
		items[i] = *st.present(&items[i])
	}

	list := &unstructured.UnstructuredList{}
	list.SetAPIVersion(st.def.apiVersion())
	list.SetKind(st.def.listKind)
	list.SetContinue(cont)
	list.Items = items

	// writeList stamps the list-level resourceVersion from the cluster counter
	// and renders server-side Table when the client's Accept asks for it.
	s.writeListWithColumns(w, r, list, st.def.tableColumns)
}

// registryBookmark builds the minimal object a BOOKMARK watch event carries for
// a registry-backed kind: just the kind's apiVersion/kind and the current
// cluster resourceVersion. When initialEvents is set (a WatchList request) it
// also carries the k8s.io/initial-events-end annotation marking the end of the
// initial-state replay, without which modern kubectl/informers hang.
func registryBookmark(st *registryStore, rv string, initialEvents bool) *unstructured.Unstructured {
	bm := &unstructured.Unstructured{}
	bm.SetAPIVersion(st.def.apiVersion())
	bm.SetKind(st.def.kind)
	bm.SetResourceVersion(rv)

	if initialEvents {
		bm.SetAnnotations(map[string]string{metav1.InitialEventsAnnotationKey: watchQueryValue})
	}

	return bm
}

// snapshotLocked returns a sorted copy of the store's items in namespace
// ("" = all). Callers hold s.mu.
func (st *registryStore) snapshotLocked(namespace string) []unstructured.Unstructured {
	out := st.refsLocked(namespace)
	for i := range out {
		out[i] = *st.present(&out[i])
	}

	return out
}

// refsLocked returns the stored objects in key order. They share their content
// with the store, so callers must copy (present) one before handing it out.
func (st *registryStore) refsLocked(namespace string) []unstructured.Unstructured {
	keys := make([]string, 0, len(st.items))
	for k := range st.items {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	out := make([]unstructured.Unstructured, 0, len(keys))

	for _, k := range keys {
		obj := st.items[k]
		if namespace != "" && obj.GetNamespace() != namespace {
			continue
		}

		out = append(out, *obj)
	}

	return out
}

func (s *ClusterState) registryCreate(w http.ResponseWriter, r *http.Request, st *registryStore, namespace string) {
	obj := &unstructured.Unstructured{}
	if !readJSON(w, r, obj) {
		return
	}

	if obj.GetName() == "" {
		k8sstatus.WriteBadRequest(w, "k8s api: "+st.def.kind+": metadata.name is required")

		return
	}

	if !bindURLNamespace(w, st, obj, namespace) {
		return
	}

	key := objKey(obj.GetNamespace(), obj.GetName())

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := st.items[key]; ok {
		k8sstatus.WriteAlreadyExists(w, "k8s api: "+st.def.kind+" already exists: "+key)

		return
	}

	obj.SetAPIVersion(st.def.apiVersion())
	obj.SetKind(st.def.kind)
	obj.SetUID(types.UID(newUID()))
	obj.SetCreationTimestamp(s.now())
	obj.SetGeneration(1)

	if !st.prepareNew(w, obj) {
		return
	}

	// Admission (opt-in) is the first gate, before dry-run echoes or quota is
	// reserved, so a denied create leaks neither.
	if handled := s.admit(w, opCreate, st.def.gvr(), obj); handled {
		return
	}

	if isDryRun(r) {
		// A dry-run must report the same 403 a real create would when the
		// namespace is at its quota limit: check (without reserving) before echo.
		if status := s.checkQuotaLocked(namespace, st.def.kind, st.def.plural); status != nil {
			k8sstatus.WriteJSON(w, int(status.Code), status)

			return
		}

		obj.SetResourceVersion(s.peekClusterRVLocked())
		k8sstatus.WriteJSON(w, http.StatusCreated, st.present(obj))

		return
	}

	// Quota is reserved only on a real (non-dry-run) create.
	if status := s.checkAndReserveQuota(namespace, st.def.kind, st.def.plural); status != nil {
		k8sstatus.WriteJSON(w, int(status.Code), status)

		return
	}

	s.stampRegistryRVLocked(obj)

	st.items[key] = obj

	s.reconcileRegistryLocked(st, obj)

	st.watch.publish(EventAdded, obj.GetNamespace(), *obj.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusCreated, st.present(obj))
}

func (s *ClusterState) registryGet(w http.ResponseWriter, r *http.Request, st *registryStore, namespace, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	obj, ok := st.items[objKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: "+st.def.kind+" not found: "+objKey(namespace, name))

		return
	}

	s.writeObjectWithColumns(w, r, st.present(obj), st.def.tableColumns)
}

func (s *ClusterState) registryUpdate(w http.ResponseWriter, r *http.Request, st *registryStore, namespace, name string) {
	in := &unstructured.Unstructured{}
	if !readJSON(w, r, in) {
		return
	}

	if rejectUpdateMismatch(w, in.GetName(), in.GetNamespace(), name, namespace) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := st.items[objKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: "+st.def.kind+" not found: "+objKey(namespace, name))

		return
	}

	in.SetNamespace(cur.GetNamespace())
	in.SetUID(cur.GetUID())
	in.SetCreationTimestamp(cur.GetCreationTimestamp())
	in.SetAPIVersion(st.def.apiVersion())
	in.SetKind(st.def.kind)
	// deletionTimestamp is server-owned: a PUT can drop a finalizer but must not
	// resurrect a Terminating object by omitting the timestamp.
	in.SetDeletionTimestamp(cur.GetDeletionTimestamp())
	st.carryOver(cur, in)
	// Bump generation when the spec changed; controllers compare it against
	// status.observedGeneration.
	if specChanged(cur, in) {
		in.SetGeneration(cur.GetGeneration() + 1)
	} else {
		in.SetGeneration(cur.GetGeneration())
	}

	if handled := s.admit(w, opUpdate, st.def.gvr(), in); handled {
		return
	}

	// A plain PUT takes/shares ownership: preserve prior managedFields and record
	// an Update entry for this fieldManager covering the fields it set.
	s.stampUpdateOwnership(in, managedFieldsOf(cur), updateFieldManager(r), st.def.apiVersion(), ownedLeaves(in.Object))

	if rejectNewFinalizers(w, st.def.group, st.def.kind, cur, in) {
		return
	}

	if isDryRun(r) {
		in.SetResourceVersion(s.peekClusterRVLocked())
		k8sstatus.WriteJSON(w, http.StatusOK, st.present(in))

		return
	}

	s.stampRegistryRVLocked(in)

	// Last finalizer removed on a Terminating object → complete the delete
	// (same teardown the immediate-delete path runs: cascade + onDelete + quota).
	if finalizersDrainedUnstructured(in) {
		s.teardownRegistryObjectLocked(st, objKey(namespace, name), in)
		st.watch.publish(EventDeleted, in.GetNamespace(), *in.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, st.present(in))

		return
	}

	st.items[objKey(namespace, name)] = in

	s.reconcileRegistryLocked(st, in)

	st.watch.publish(EventModified, in.GetNamespace(), *in.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, st.present(in))
}

func (s *ClusterState) registryPatch(w http.ResponseWriter, r *http.Request, st *registryStore, namespace, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := st.items[objKey(namespace, name)]
	if !ok {
		s.registryPatchOnMissingLocked(w, r, st, namespace, name)

		return
	}

	// Snapshot server-owned metadata before the patch so an RFC-7396 null-delete
	// (e.g. `{"metadata":{"deletionTimestamp":null}}`) cannot resurrect or
	// re-identify the object: mirrors the PUT path's guard.
	prevDeletion := cur.GetDeletionTimestamp()
	prevUID := cur.GetUID()
	prevCreation := cur.GetCreationTimestamp()

	patched, ok := s.patchRegistryObject(w, r, st, cur)
	if !ok {
		return
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if rejectUpdateMismatch(w, patched.GetName(), patched.GetNamespace(), name, namespace) {
		return
	}

	patched.SetDeletionTimestamp(prevDeletion)
	patched.SetUID(prevUID)
	patched.SetCreationTimestamp(prevCreation)
	st.carryOver(cur, patched)

	// A non-apply patch takes/shares ownership: record an Update entry for its
	// fieldManager covering the fields it changed. Apply-patch handled its own
	// managedFields in serverSideApply.
	if r.Header.Get("Content-Type") != contentTypeApplyPatch {
		s.stampUpdateOwnership(patched, managedFieldsOf(cur), updateFieldManager(r),
			st.def.apiVersion(), changedLeaves(cur.Object, patched.Object))
	}

	if specChanged(cur, patched) {
		patched.SetGeneration(cur.GetGeneration() + 1)
	}

	if handled := s.admit(w, opUpdate, st.def.gvr(), patched); handled {
		return
	}

	if rejectNewFinalizers(w, st.def.group, st.def.kind, cur, patched) {
		return
	}

	if isDryRun(r) {
		patched.SetResourceVersion(s.peekClusterRVLocked())
		k8sstatus.WriteJSON(w, http.StatusOK, st.present(patched))

		return
	}

	s.stampRegistryRVLocked(patched)

	// A patch that removes the last finalizer from a Terminating object completes
	// the delete (the patch was applied onto cur, so it inherits its
	// deletionTimestamp), running the same teardown as the immediate-delete path.
	if finalizersDrainedUnstructured(patched) {
		s.teardownRegistryObjectLocked(st, objKey(namespace, name), patched)
		st.watch.publish(EventDeleted, patched.GetNamespace(), *patched.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, st.present(patched))

		return
	}

	st.items[objKey(namespace, name)] = patched

	s.reconcileRegistryLocked(st, patched)

	st.watch.publish(EventModified, patched.GetNamespace(), *patched.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, st.present(patched))
}

// registryPatchOnMissingLocked handles a patch whose target does not exist: a
// server-side apply creates it (upstream SSA semantics), any other patch 404s.
// The caller holds s.mu.
func (s *ClusterState) registryPatchOnMissingLocked(
	w http.ResponseWriter, r *http.Request, st *registryStore, namespace, name string,
) {
	if r.Header.Get("Content-Type") == contentTypeApplyPatch {
		s.registryApplyCreateLocked(w, r, st, namespace, name)

		return
	}

	k8sstatus.WriteNotFound(w, "k8s api: "+st.def.kind+" not found: "+objKey(namespace, name))
}

// registryApplyCreateLocked creates a registry object from a server-side apply
// body whose target name doesn't exist yet (upstream SSA creates on apply). It
// records an Apply managedFields entry and runs the same admission, quota,
// reconcile, and watch path as a POST create. The caller holds s.mu.
func (s *ClusterState) registryApplyCreateLocked(
	w http.ResponseWriter, r *http.Request, st *registryStore, namespace, name string,
) {
	base := &unstructured.Unstructured{Object: map[string]any{}}
	base.SetAPIVersion(st.def.apiVersion())
	base.SetKind(st.def.kind)
	base.SetName(name)

	if st.def.namespaced {
		base.SetNamespace(namespace)
	}

	obj, ok := s.serverSideApply(w, r, st.def.apiVersion(), base)
	if !ok {
		return
	}

	// URL identity and server-owned fields win over anything the apply body set.
	obj.SetName(name)
	obj.SetNamespace(base.GetNamespace())
	obj.SetAPIVersion(st.def.apiVersion())
	obj.SetKind(st.def.kind)
	obj.SetUID(types.UID(newUID()))
	obj.SetCreationTimestamp(s.now())
	obj.SetGeneration(1)

	if !st.prepareNew(w, obj) {
		return
	}

	if handled := s.admit(w, opCreate, st.def.gvr(), obj); handled {
		return
	}

	if isDryRun(r) {
		if status := s.checkQuotaLocked(namespace, st.def.kind, st.def.plural); status != nil {
			k8sstatus.WriteJSON(w, int(status.Code), status)

			return
		}

		obj.SetResourceVersion(s.peekClusterRVLocked())
		k8sstatus.WriteJSON(w, http.StatusCreated, st.present(obj))

		return
	}

	if status := s.checkAndReserveQuota(namespace, st.def.kind, st.def.plural); status != nil {
		k8sstatus.WriteJSON(w, int(status.Code), status)

		return
	}

	s.stampRegistryRVLocked(obj)
	st.items[objKey(obj.GetNamespace(), name)] = obj

	s.reconcileRegistryLocked(st, obj)

	st.watch.publish(EventAdded, obj.GetNamespace(), *obj.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusCreated, st.present(obj))
}

func (s *ClusterState) registryDelete(w http.ResponseWriter, r *http.Request, st *registryStore, namespace, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := objKey(namespace, name)

	obj, ok := st.items[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: "+st.def.kind+" not found: "+key)

		return
	}

	if !checkPreconditions(w, r, st.def.kind, obj) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, st.present(obj))

		return
	}

	// Finalizer-gated deletion: an object with finalizers goes Terminating
	// (deletionTimestamp stamped) and stays until the last finalizer is removed
	// via a later update/patch, rather than being deleted now.
	s.applyPropagationLocked(r, st.def.group, st.def.kind, obj)

	if s.markForDeletionUnstructured(obj) {
		s.stampRegistryRVLocked(obj)
		st.watch.publish(EventModified, obj.GetNamespace(), *obj.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, st.present(obj))

		return
	}

	s.stampRegistryRVLocked(obj)
	s.teardownRegistryObjectLocked(st, key, obj)

	st.watch.publish(EventDeleted, obj.GetNamespace(), *obj.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, st.present(obj))
}

// teardownRegistryObjectLocked performs the final removal of a registry object
// once it is finalizer-free (never had finalizers, or the last one just
// drained): it drops the object, cascades to anything it owns, runs
// kind-specific teardown (the CRD kind deregisters its CR store + discovery
// entry here), and recomputes any quota it counted against. Shared by the
// immediate-delete path and the finalizer-drain completions in registryUpdate/
// registryPatch so every path finalizes identically. Callers hold s.mu.
func (s *ClusterState) teardownRegistryObjectLocked(st *registryStore, key string, obj *unstructured.Unstructured) {
	delete(st.items, key)

	// Cascade: garbage-collect anything this object owns (its controlled Pods
	// and any registry-backed children carrying its ownerReference).
	s.collectGarbageLocked(obj.GetUID())

	// Kind-specific cleanup (the CRD kind deregisters its CR store here).
	if st.def.onDelete != nil {
		st.def.onDelete(s, obj)
	}

	// A quota-counted object going away must drop status.used back to the live
	// count (recompute so a cascade that removed several at once stays correct).
	s.releaseQuotaLocked(obj.GetNamespace(), st.def.kind, st.def.plural)
}

// applyUnstructuredPatch merges a JSON-merge-patch body into cur and returns the
// result. Strategic-merge and apply patches are accepted and treated as a merge
// (a documented emulation: the mock has no strategic metadata / field managers).
func (*ClusterState) applyUnstructuredPatch(
	w http.ResponseWriter, r *http.Request, cur *unstructured.Unstructured,
) (*unstructured.Unstructured, bool) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: read patch body: "+err.Error())

		return nil, false
	}

	curBytes, err := json.Marshal(cur.Object)
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: marshal current object: "+err.Error())

		return nil, false
	}

	// JSONPatch (RFC 6902) is op-based; everything else (merge, strategic-merge,
	// apply) is applied as an RFC 7396 merge. unstructured has no struct tags
	// for real strategic merging, so strategic degrades to merge (documented).
	var merged []byte

	switch ct := r.Header.Get("Content-Type"); ct {
	case contentTypeJSONPatch:
		m, jok := applyRFC6902(w, curBytes, body)
		if !jok {
			return nil, false
		}

		return decodeUnstructured(w, m)
	case "", contentTypeJSON, contentTypeJSONMergePatch,
		contentTypeStrategicMerge, contentTypeApplyPatch:
		merged, err = mergePatch(curBytes, body)
		if err != nil {
			k8sstatus.WriteBadRequest(w, "k8s api: apply patch: "+err.Error())

			return nil, false
		}
	default:
		k8sstatus.WriteBadRequest(w, "k8s api: unsupported patch content-type: "+ct)

		return nil, false
	}

	return decodeUnstructured(w, merged)
}

// decodeUnstructured decodes patched JSON via Unstructured (not plain
// json.Unmarshal into a map): the unstructured scheme preserves whole-number
// JSON as int64, whereas encoding/json yields float64. unstructured.NestedInt64
// accepts only int64, so a float64 would make every integer field (notably
// spec.replicas) read as 0, and a merge-patch to scale up would silently scale
// the workload to zero.
func decodeUnstructured(w http.ResponseWriter, merged []byte) (*unstructured.Unstructured, bool) {
	out := &unstructured.Unstructured{}
	if err := out.UnmarshalJSON(merged); err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: decode patched object: "+err.Error())

		return nil, false
	}

	return out, true
}

// applyRFC6902 applies a JSONPatch (RFC 6902) op array to curBytes.
func applyRFC6902(w http.ResponseWriter, curBytes, patch []byte) ([]byte, bool) {
	p, err := jsonpatch.DecodePatch(patch)
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: decode json patch: "+err.Error())

		return nil, false
	}

	merged, err := p.Apply(curBytes)
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: apply json patch: "+err.Error())

		return nil, false
	}

	return merged, true
}

// specChanged reports whether the two objects' spec differ (used to decide
// whether to bump .metadata.generation).
func specChanged(a, b *unstructured.Unstructured) bool {
	as, _, _ := unstructured.NestedFieldNoCopy(a.Object, "spec")
	bs, _, _ := unstructured.NestedFieldNoCopy(b.Object, "spec")
	ab, _ := json.Marshal(as)
	bb, _ := json.Marshal(bs)

	return !bytes.Equal(ab, bb)
}

func (st *registryStore) prepareNew(w http.ResponseWriter, obj *unstructured.Unstructured) bool {
	return st.def.prepareCreate == nil || st.def.prepareCreate(w, obj)
}

func (st *registryStore) carryOver(cur, next *unstructured.Unstructured) {
	if st.def.prepareUpdate != nil {
		st.def.prepareUpdate(cur, next)
	}
}

// present returns an independent object in the requested served version.
func (st *registryStore) present(obj *unstructured.Unstructured) *unstructured.Unstructured {
	out := obj.DeepCopy()
	out.SetAPIVersion(st.def.apiVersion())

	return out
}

// bindURLNamespace sets a namespaced object's namespace to the URL's, writing
// a 400 and returning false when the body names a different one.
func bindURLNamespace(w http.ResponseWriter, st *registryStore, obj *unstructured.Unstructured, namespace string) bool {
	if !st.def.namespaced {
		return true
	}

	if rejectURLMismatch(w, "", obj.GetNamespace(), "", namespace) {
		return false
	}

	obj.SetNamespace(namespace)

	return true
}

// patchRegistryObject applies a PATCH body to cur. Server-side apply tracks
// field ownership and conflicts (managedFields); every other content type is a
// plain merge, strategic or JSON patch.
func (s *ClusterState) patchRegistryObject(
	w http.ResponseWriter, r *http.Request, st *registryStore, cur *unstructured.Unstructured,
) (*unstructured.Unstructured, bool) {
	if r.Header.Get("Content-Type") == contentTypeApplyPatch {
		return s.serverSideApply(w, r, st.def.apiVersion(), cur)
	}

	return s.applyUnstructuredPatch(w, r, cur)
}
