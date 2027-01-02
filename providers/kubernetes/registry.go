package kubernetes

import (
	"bytes"
	"encoding/json"
	"sort"
	"sync"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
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
	// categories are what `kubectl get <category>` finds the kind by.
	categories []string
	// reconcile runs (under s.mu) after a successful create/update/patch to
	// materialize children and refresh status. nil = plain CRUD store.
	reconcile func(s *ClusterState, obj *unstructured.Unstructured)
	// onDelete runs (under s.mu) after a successful delete. Used by the CRD kind
	// to deregister the custom resource's store and cascade-delete its objects.
	onDelete func(s *ClusterState, obj *unstructured.Unstructured)
	// prepareCreate defaults and validates a new object before admission.
	// prepareUpdate carries server-generated fields over to a replacement.
	prepareCreate func(obj *unstructured.Unstructured) error
	prepareUpdate func(cur, next *unstructured.Unstructured)
	// validateCreate checks a new object after admission, as webhooks changed it.
	validateCreate func(obj *unstructured.Unstructured) error
	// validateUpdate checks a replacement or patched object after admission, as
	// the apiserver validates an update like a create.
	validateUpdate func(obj *unstructured.Unstructured) error
	// selectableFields are the dot paths a CRD version declares usable in a
	// fieldSelector (spec.versions[].selectableFields).
	selectableFields []string
	// custom marks a CRD-defined kind.
	custom bool
}

func (d *resourceDef) groupKind() schema.GroupKind {
	return schema.GroupKind{Group: d.group, Kind: d.kind}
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
// re-applying a CRD keeps the existing store and its objects, and takes over
// the categories. The def is replaced, not changed: readers hold it without mu.
func (r *registry) addStore(d *resourceDef) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := regKey(d.group, d.version, d.plural)
	if st, ok := r.stores[key]; ok {
		def := *st.def
		def.categories = d.categories
		r.stores[key] = &registryStore{def: &def, items: st.items, watch: st.watch}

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

// doRegistry serves a generic verb on a registry-backed kind.
func (s *ClusterState) doRegistry(st *registryStore, req *Request) (*Result, error) {
	if req.Subresource != "" {
		return s.registrySubresource(st, req)
	}

	if st.def.namespaced && req.Namespace == "" {
		// Cluster-wide list across namespaces (GET only).
		if req.Verb != VerbGet && req.Verb != VerbList {
			return nil, methodNotAllowed(st.def.plural + " cluster-wide: method not allowed: " + req.method())
		}

		return s.registryList(st, "", req)
	}

	if st.def.namespaced && !s.namespaceExists(req.Namespace) {
		return nil, objectNotFound("", resourceNamespaces, req.Namespace)
	}

	if req.Name == "" {
		return s.registryCollection(st, req)
	}

	return s.registryItem(st, req)
}

func (s *ClusterState) registryCollection(st *registryStore, req *Request) (*Result, error) {
	switch req.Verb {
	case VerbGet, VerbList:
		return s.registryList(st, req.Namespace, req)
	case VerbCreate:
		return s.registryCreate(st, req)
	case VerbDeleteCollection:
		return s.registryDeleteCollection(st, req)
	default:
		return nil, methodNotAllowed(st.def.plural + " collection: method not allowed: " + req.method())
	}
}

func (s *ClusterState) registryItem(st *registryStore, req *Request) (*Result, error) {
	switch req.Verb {
	case VerbGet, VerbList:
		return s.registryGet(st, req)
	case VerbUpdate:
		return s.registryUpdate(st, req)
	case VerbPatch:
		return s.registryPatch(st, req)
	case VerbDelete:
		return s.registryDelete(st, req)
	default:
		return nil, methodNotAllowed(st.def.plural + " item: method not allowed: " + req.method())
	}
}

func (s *ClusterState) registryList(st *registryStore, namespace string, req *Request) (*Result, error) {
	sel, err := s.selectionFor(req)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	// Filter and page before copying, so a chunked list of a large kind does
	// not deep-copy every object for every page.
	items, cont, err := pageOf(st.refsLocked(namespace), sel, req.Options.Limit, req.Options.Continue)
	if err != nil {
		return nil, err
	}

	for i := range items {
		items[i] = *st.present(&items[i])
	}

	list := &unstructured.UnstructuredList{}
	list.SetAPIVersion(st.def.apiVersion())
	list.SetKind(st.def.listKind)
	list.SetContinue(cont)
	list.SetResourceVersion(s.clusterRVLocked())
	list.Items = items

	return &Result{Object: list, Kind: st.def.groupKind()}, nil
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
		bm.SetAnnotations(map[string]string{metav1.InitialEventsAnnotationKey: initialEventsEnd})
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

func (s *ClusterState) registryCreate(st *registryStore, req *Request) (*Result, error) {
	obj := &unstructured.Unstructured{}
	if err := decodeObject(req.Body, obj); err != nil {
		return nil, err
	}

	if obj.GetName() == "" {
		return nil, badRequest(st.def.kind + ": metadata.name is required")
	}

	if err := bindURLNamespace(st, obj, req.Namespace); err != nil {
		return nil, err
	}

	key := objKey(obj.GetNamespace(), obj.GetName())

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := st.items[key]; ok {
		return nil, objectAlreadyExists(st.def.group, st.def.plural, obj.GetName())
	}

	obj.SetAPIVersion(st.def.apiVersion())
	obj.SetKind(st.def.kind)
	obj.SetUID(req.newObjectUID())
	obj.SetCreationTimestamp(s.now())
	obj.SetGeneration(1)

	return s.storeNewLocked(st, req, obj)
}

// storeNewLocked admits and stores a new registry object, for a create and
// for a server-side apply that creates. Admission (opt-in) is the first gate,
// before a dry run echoes or quota is reserved, so a denied create leaks
// neither. Callers hold s.mu.
func (s *ClusterState) storeNewLocked(st *registryStore, req *Request, obj *unstructured.Unstructured) (*Result, error) {
	if err := st.prepareNew(obj); err != nil {
		return nil, err
	}

	if err := s.admission(req, opCreate, st.def.gvr(), obj); err != nil {
		return nil, err
	}

	if st.def.validateCreate != nil {
		if err := st.def.validateCreate(obj); err != nil {
			return nil, err
		}
	}

	// Quota counts against the URL's namespace.
	namespace := req.Namespace

	if req.dryRun() {
		// A dry run must report the same 403 a real create would when the
		// namespace is at its quota limit: check (without reserving) before echo.
		if status := s.checkQuotaLocked(namespace, st.def.kind, st.def.plural, obj); status != nil {
			return nil, statusError(status)
		}

		obj.SetResourceVersion(s.peekClusterRVLocked())

		return &Result{Object: st.present(obj), Created: true}, nil
	}

	// Quota is reserved only on a real (non-dry-run) create.
	if status := s.checkAndReserveQuota(namespace, st.def.kind, st.def.plural, obj); status != nil {
		return nil, statusError(status)
	}

	s.stampRegistryRVLocked(obj)

	st.items[objKey(obj.GetNamespace(), obj.GetName())] = obj

	s.reconcileRegistryLocked(st, obj)

	st.watch.publish(EventAdded, obj.GetNamespace(), *obj.DeepCopy())

	return &Result{Object: st.present(obj), Created: true}, nil
}

func (s *ClusterState) registryGet(st *registryStore, req *Request) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	obj, ok := st.items[objKey(req.Namespace, req.Name)]
	if !ok {
		return nil, objectNotFound(st.def.group, st.def.plural, req.Name)
	}

	return &Result{Object: st.present(obj), Kind: st.def.groupKind()}, nil
}

func (s *ClusterState) registryUpdate(st *registryStore, req *Request) (*Result, error) {
	namespace, name := req.Namespace, req.Name

	in := &unstructured.Unstructured{}
	if err := decodeObject(req.Body, in); err != nil {
		return nil, err
	}

	if err := updateMismatch(in.GetName(), in.GetNamespace(), name, namespace); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := st.items[objKey(namespace, name)]
	if !ok {
		return nil, objectNotFound(st.def.group, st.def.plural, name)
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

	if err := s.admission(req, opUpdate, st.def.gvr(), in); err != nil {
		return nil, err
	}

	if err := st.validateUpdated(in); err != nil {
		return nil, err
	}

	// A plain PUT takes/shares ownership: preserve prior managedFields and record
	// an Update entry for this fieldManager covering the fields it set.
	s.stampUpdateOwnership(in, managedFieldsOf(cur), updateManager(&req.Options), st.def.apiVersion(), ownedLeaves(in.Object))

	return s.storeChangedLocked(st, req, cur, in)
}

// storeChangedLocked stores the new state of an existing registry object
// after an update or patch. Removing the last finalizer of a Terminating
// object completes the delete, with the same teardown as an immediate delete
// (cascade, onDelete and quota). Callers hold s.mu.
func (s *ClusterState) storeChangedLocked(st *registryStore, req *Request, cur, next *unstructured.Unstructured) (*Result, error) {
	if st.def.group == apiGroupApps && st.def.plural == controllerRevisions {
		if err := validateRevisionData(cur, next); err != nil {
			return nil, err
		}
	}

	if err := newFinalizersError(st.def.group, st.def.kind, cur, next); err != nil {
		return nil, err
	}

	if st.def.plural == resourcePVCs && !finalizersDrainedUnstructured(next) {
		if status := s.checkPVCResizeQuotaLocked(req.Namespace, cur, next); status != nil {
			return nil, statusError(status)
		}
	}

	if req.dryRun() {
		next.SetResourceVersion(s.peekClusterRVLocked())

		return &Result{Object: st.present(next)}, nil
	}

	s.stampRegistryRVLocked(next)

	key := objKey(req.Namespace, req.Name)

	if finalizersDrainedUnstructured(next) {
		s.teardownRegistryObjectLocked(st, key, next)
		st.watch.publish(EventDeleted, next.GetNamespace(), *next.DeepCopy())

		return &Result{Object: st.present(next)}, nil
	}

	st.items[key] = next

	if st.def.plural == resourcePVCs {
		s.releaseQuotaLocked(next.GetNamespace(), st.def.kind, st.def.plural)
	}

	s.reconcileRegistryLocked(st, next)

	st.watch.publish(EventModified, next.GetNamespace(), *next.DeepCopy())

	return &Result{Object: st.present(next)}, nil
}

func (s *ClusterState) registryPatch(st *registryStore, req *Request) (*Result, error) {
	namespace, name := req.Namespace, req.Name

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := st.items[objKey(namespace, name)]
	if !ok {
		// A server-side apply creates a missing target (upstream SSA
		// semantics); any other patch 404s.
		if req.PatchType == contentTypeApplyPatch {
			return s.registryApplyCreateLocked(st, req)
		}

		return nil, objectNotFound(st.def.group, st.def.plural, name)
	}

	// Snapshot server-owned metadata before the patch so an RFC-7396 null-delete
	// (e.g. `{"metadata":{"deletionTimestamp":null}}`) cannot resurrect or
	// re-identify the object: mirrors the PUT path's guard.
	prevDeletion := cur.GetDeletionTimestamp()
	prevUID := cur.GetUID()
	prevCreation := cur.GetCreationTimestamp()

	patched, err := s.patchRegistryObject(req, st, cur)
	if err != nil {
		return nil, err
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if err := updateMismatch(patched.GetName(), patched.GetNamespace(), name, namespace); err != nil {
		return nil, err
	}

	patched.SetDeletionTimestamp(prevDeletion)
	patched.SetUID(prevUID)
	patched.SetCreationTimestamp(prevCreation)
	st.carryOver(cur, patched)

	// A non-apply patch takes/shares ownership: record an Update entry for its
	// fieldManager covering the fields it changed. Apply-patch handled its own
	// managedFields in serverSideApply.
	if req.PatchType != contentTypeApplyPatch {
		s.stampUpdateOwnership(patched, managedFieldsOf(cur), updateManager(&req.Options),
			st.def.apiVersion(), changedLeaves(cur.Object, patched.Object))
	}

	if specChanged(cur, patched) {
		patched.SetGeneration(cur.GetGeneration() + 1)
	}

	if err := s.admission(req, opUpdate, st.def.gvr(), patched); err != nil {
		return nil, err
	}

	if err := st.validateUpdated(patched); err != nil {
		return nil, err
	}

	return s.storeChangedLocked(st, req, cur, patched)
}

// registryApplyCreateLocked creates a registry object from a server-side apply
// body whose target name doesn't exist yet (upstream SSA creates on apply). It
// records an Apply managedFields entry and runs the same admission, quota,
// reconcile, and watch path as a create. The caller holds s.mu.
func (s *ClusterState) registryApplyCreateLocked(st *registryStore, req *Request) (*Result, error) {
	name := req.Name

	base := &unstructured.Unstructured{Object: map[string]any{}}
	base.SetAPIVersion(st.def.apiVersion())
	base.SetKind(st.def.kind)
	base.SetName(name)

	if st.def.namespaced {
		base.SetNamespace(req.Namespace)
	}

	obj, err := s.serverSideApply(req, st.def.apiVersion(), base)
	if err != nil {
		return nil, err
	}

	// URL identity and server-owned fields win over anything the apply body set.
	obj.SetName(name)
	obj.SetNamespace(base.GetNamespace())
	obj.SetAPIVersion(st.def.apiVersion())
	obj.SetKind(st.def.kind)
	obj.SetUID(req.newObjectUID())
	obj.SetCreationTimestamp(s.now())
	obj.SetGeneration(1)

	return s.storeNewLocked(st, req, obj)
}

func (s *ClusterState) registryDelete(st *registryStore, req *Request) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := objKey(req.Namespace, req.Name)

	obj, ok := st.items[key]
	if !ok {
		return nil, objectNotFound(st.def.group, st.def.plural, req.Name)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, st.def.kind, obj); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: st.present(obj)}, nil
	}

	// Finalizer-gated deletion: an object with finalizers goes Terminating
	// (deletionTimestamp stamped) and stays until the last finalizer is removed
	// via a later update/patch, rather than being deleted now.
	s.propagateLocked(&req.Options.Delete, st.def.group, st.def.kind, obj)

	if s.markForDeletionUnstructured(obj) {
		s.stampRegistryRVLocked(obj)
		st.watch.publish(EventModified, obj.GetNamespace(), *obj.DeepCopy())

		return &Result{Object: st.present(obj)}, nil
	}

	s.stampRegistryRVLocked(obj)
	s.teardownRegistryObjectLocked(st, key, obj)

	st.watch.publish(EventDeleted, obj.GetNamespace(), *obj.DeepCopy())

	return &Result{Object: st.present(obj)}, nil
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

// applyUnstructuredPatch applies a patch body to cur and returns the result.
// JSONPatch (RFC 6902) is op-based; merge, strategic-merge and apply are
// applied as an RFC 7396 merge: unstructured has no struct tags for real
// strategic merging, so strategic degrades to merge (documented).
func applyUnstructuredPatch(req *Request, cur *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	curBytes, err := json.Marshal(cur.Object)
	if err != nil {
		return nil, badRequest("marshal current object: " + err.Error())
	}

	switch ct := req.PatchType; ct {
	case contentTypeJSONPatch:
		merged, err := applyRFC6902(curBytes, req.Body)
		if err != nil {
			return nil, err
		}

		return decodeUnstructured(merged)
	case "", contentTypeJSON, contentTypeJSONMergePatch,
		contentTypeStrategicMerge, contentTypeApplyPatch:
		merged, err := mergePatch(curBytes, req.Body)
		if err != nil {
			return nil, badRequest("apply patch: " + err.Error())
		}

		return decodeUnstructured(merged)
	default:
		return nil, badRequest("unsupported patch content-type: " + ct)
	}
}

// decodeUnstructured decodes patched JSON via Unstructured (not plain
// json.Unmarshal into a map): the unstructured scheme preserves whole-number
// JSON as int64, whereas encoding/json yields float64. unstructured.NestedInt64
// accepts only int64, so a float64 would make every integer field (notably
// spec.replicas) read as 0, and a merge-patch to scale up would silently scale
// the workload to zero.
func decodeUnstructured(merged []byte) (*unstructured.Unstructured, error) {
	out := &unstructured.Unstructured{}
	if err := out.UnmarshalJSON(merged); err != nil {
		return nil, badRequest("decode patched object: " + err.Error())
	}

	return out, nil
}

// applyRFC6902 applies a JSONPatch (RFC 6902) op array to curBytes.
func applyRFC6902(curBytes, patch []byte) ([]byte, error) {
	p, err := jsonpatch.DecodePatch(patch)
	if err != nil {
		return nil, badRequest("decode json patch: " + err.Error())
	}

	merged, err := p.Apply(curBytes)
	if err != nil {
		return nil, badRequest("apply json patch: " + err.Error())
	}

	return merged, nil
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

func (st *registryStore) prepareNew(obj *unstructured.Unstructured) error {
	if st.def.prepareCreate == nil {
		return nil
	}

	return st.def.prepareCreate(obj)
}

func (st *registryStore) validateUpdated(obj *unstructured.Unstructured) error {
	if st.def.validateUpdate == nil {
		return nil
	}

	return st.def.validateUpdate(obj)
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

// bindURLNamespace sets a namespaced object's namespace to the URL's, or
// answers 400 when the body names a different one.
func bindURLNamespace(st *registryStore, obj *unstructured.Unstructured, namespace string) error {
	if !st.def.namespaced {
		return nil
	}

	if err := urlMismatch("", obj.GetNamespace(), "", namespace); err != nil {
		return err
	}

	obj.SetNamespace(namespace)

	return nil
}

// patchRegistryObject applies a patch body to cur. Server-side apply tracks
// field ownership and conflicts (managedFields); every other content type is a
// plain merge, strategic or JSON patch.
func (s *ClusterState) patchRegistryObject(
	req *Request, st *registryStore, cur *unstructured.Unstructured,
) (*unstructured.Unstructured, error) {
	if req.PatchType == contentTypeApplyPatch {
		return s.serverSideApply(req, st.def.apiVersion(), cur)
	}

	if req.PatchType == contentTypeStrategicMerge && st.def.apiVersion() == apiVersionAppsV1 &&
		(st.def.kind == kindStatefulSet || st.def.kind == kindDaemonSet) {
		current, err := json.Marshal(cur.Object)
		if err != nil {
			return nil, badRequest("marshal current workload: " + err.Error())
		}

		return patchWorkload(req, current, st.def.kind)
	}

	return applyUnstructuredPatch(req, cur)
}
