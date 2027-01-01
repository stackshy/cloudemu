package kubernetes

import (
	"cmp"
	"slices"
	"sync"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// objRef names one stored object.
type objRef struct {
	kind      schema.GroupKind
	namespace string
	name      string
}

func compareRefs(a, b objRef) int {
	return cmp.Or(
		cmp.Compare(a.kind.Group, b.kind.Group), cmp.Compare(a.kind.Kind, b.kind.Kind),
		cmp.Compare(a.namespace, b.namespace), cmp.Compare(a.name, b.name),
	)
}

type gcEntry struct {
	uid    types.UID
	owners []metav1.OwnerReference
}

// gcIndex is the ownership graph, kept from published changes. Only objects
// that carry ownerReferences have an entry.
type gcIndex struct {
	mu      sync.Mutex
	entries map[objRef]gcEntry
	// byUID finds an entry by its object's UID.
	byUID map[types.UID]objRef
	// dependents maps an owner UID to the objects referencing it.
	dependents map[types.UID]map[objRef]bool
	// pending are the objects whose references need checking, and gone the
	// deleted owners that led there.
	pending map[objRef]bool
	gone    map[types.UID]bool
}

func newGCIndex() *gcIndex {
	x := &gcIndex{}
	x.reset()

	return x
}

func (x *gcIndex) reset() {
	x.mu.Lock()
	defer x.mu.Unlock()

	x.entries, x.byUID = map[objRef]gcEntry{}, map[types.UID]objRef{}
	x.dependents = map[types.UID]map[objRef]bool{}
	x.pending, x.gone = map[objRef]bool{}, map[types.UID]bool{}
}

func sameOwner(a, b metav1.OwnerReference) bool { //nolint:gocritic // hugeParam: slices.EqualFunc signature.
	return a.UID == b.UID && a.Name == b.Name && a.Kind == b.Kind && a.APIVersion == b.APIVersion
}

// observe records a change to the object at ref.
func (x *gcIndex) observe(event string, ref objRef, obj metav1.Object) {
	x.mu.Lock()
	defer x.mu.Unlock()

	old, had := x.entries[ref]
	uid := obj.GetUID()

	if event == EventDeleted {
		x.unlinkLocked(ref, old)
		x.ownerGoneLocked(uid)

		return
	}

	owners := obj.GetOwnerReferences()
	if had && old.uid == uid && slices.EqualFunc(old.owners, owners, sameOwner) {
		return
	}

	x.unlinkLocked(ref, old)

	if had && old.uid != uid {
		x.ownerGoneLocked(old.uid)
	}

	if len(owners) == 0 {
		return
	}

	x.entries[ref] = gcEntry{uid: uid, owners: slices.Clone(owners)}
	x.byUID[uid] = ref
	x.pending[ref] = true

	for i := range owners {
		set := x.dependents[owners[i].UID]
		if set == nil {
			set = map[objRef]bool{}
			x.dependents[owners[i].UID] = set
		}

		set[ref] = true
	}
}

func (x *gcIndex) unlinkLocked(ref objRef, entry gcEntry) {
	for i := range entry.owners {
		uid := entry.owners[i].UID
		delete(x.dependents[uid], ref)

		if len(x.dependents[uid]) == 0 {
			delete(x.dependents, uid)
		}
	}

	delete(x.byUID, entry.uid)
	delete(x.entries, ref)
}

// ownerGoneLocked queues the dependents of a deleted object.
func (x *gcIndex) ownerGoneLocked(uid types.UID) {
	for ref := range x.dependents[uid] {
		x.pending[ref] = true
		x.gone[uid] = true
	}
}

func (x *gcIndex) hasPending() bool {
	x.mu.Lock()
	defer x.mu.Unlock()

	return len(x.pending) > 0
}

// take drains the queue, recording in gone the deleted owners that filled it.
func (x *gcIndex) take(gone map[types.UID]bool) []objRef {
	x.mu.Lock()
	defer x.mu.Unlock()

	for uid := range x.gone {
		gone[uid] = true
	}

	refs := make([]objRef, 0, len(x.pending))
	for ref := range x.pending {
		refs = append(refs, ref)
	}

	clear(x.pending)
	clear(x.gone)
	slices.SortFunc(refs, compareRefs)

	return refs
}

// queue marks the dependents of a deleted UID for checking.
func (x *gcIndex) queue(uid types.UID) {
	x.mu.Lock()
	defer x.mu.Unlock()

	x.ownerGoneLocked(uid)
}

// dependentsOf lists the objects referencing uid.
func (x *gcIndex) dependentsOf(uid types.UID) []objRef {
	x.mu.Lock()
	defer x.mu.Unlock()

	refs := make([]objRef, 0, len(x.dependents[uid]))
	for ref := range x.dependents[uid] {
		refs = append(refs, ref)
	}

	slices.SortFunc(refs, compareRefs)

	return refs
}

// ownersOf returns the UIDs that own the object with UID uid.
func (x *gcIndex) ownersOf(uid types.UID) []types.UID {
	x.mu.Lock()
	defer x.mu.Unlock()

	entry := x.entries[x.byUID[uid]]
	if entry.uid != uid {
		return nil
	}

	out := make([]types.UID, 0, len(entry.owners))
	for i := range entry.owners {
		out = append(out, entry.owners[i].UID)
	}

	return out
}

// observeEvent is the broadcasters' hook: obj is the published copy, and kind
// the broadcaster's when the object does not carry its own.
func (x *gcIndex) observeEvent(event string, kind schema.GroupKind, obj any) {
	var meta metav1.Object

	switch o := obj.(type) {
	case unstructured.Unstructured:
		meta, kind = &o, o.GroupVersionKind().GroupKind()
	case corev1.ConfigMap:
		meta = &o
	case corev1.Secret:
		meta = &o
	case corev1.ServiceAccount:
		meta = &o
	case corev1.Service:
		meta = &o
	case corev1.Endpoints:
		meta = &o
	case corev1.Pod:
		meta = &o
	case corev1.Namespace:
		meta = &o
	case appsv1.Deployment:
		meta = &o
	default:
		return
	}

	x.observe(event, objRef{kind: kind, namespace: meta.GetNamespace(), name: meta.GetName()}, meta)
}

func (x *gcIndex) hook(kind schema.GroupKind) func(string, any) {
	return func(event string, obj any) { x.observeEvent(event, kind, obj) }
}

// reindexLocked rebuilds the index from the stores, after a restore replaced
// them. Callers hold s.mu.
func (s *ClusterState) reindexLocked() {
	s.gc.reset()

	indexTyped(s.gc, schema.GroupKind{Kind: kindConfigMap}, s.configMaps)
	indexTyped(s.gc, schema.GroupKind{Kind: kindSecret}, s.secrets)
	indexTyped(s.gc, schema.GroupKind{Kind: kindServiceAccount}, s.serviceAccounts)
	indexTyped(s.gc, schema.GroupKind{Kind: kindService}, s.services)
	indexTyped(s.gc, schema.GroupKind{Kind: kindEndpoints}, s.endpoints)
	indexTyped(s.gc, schema.GroupKind{Kind: kindPod}, s.pods)
	indexTyped(s.gc, schema.GroupKind{Group: apiGroupApps, Kind: hpaTargetKindDeployment}, s.deployments)
	indexTyped(s.gc, schema.GroupKind{Group: apiGroupPolicy, Kind: kindPDB}, s.pdbs)

	for _, st := range s.reg.stores {
		kind := schema.GroupKind{Group: st.def.group, Kind: st.def.kind}
		indexTyped(s.gc, kind, st.items)
	}
}

func indexTyped[V any, P interface {
	*V
	metav1.Object
}](x *gcIndex, kind schema.GroupKind, items map[string]P) {
	for _, obj := range items {
		x.observe(EventAdded, objRef{kind: kind, namespace: obj.GetNamespace(), name: obj.GetName()}, obj)
	}
}
