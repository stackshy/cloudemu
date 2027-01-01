package kubernetes

import (
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// The garbage collector. It is driven by an index of the ownership graph that
// follows every published change, so a write costs nothing unless it deletes an
// owner or adds or changes ownerReferences. An object whose owners are all gone is deleted in the
// background; one that still has a live owner only loses the dangling
// references. An owner recreated under the same name has a new UID, so the old
// reference counts as gone. A reference to a kind the emulator does not serve
// is left alone, as upstream cannot resolve it either.

const (
	kindService        = "Service"
	kindConfigMap      = "ConfigMap"
	kindSecret         = "Secret"
	kindServiceAccount = "ServiceAccount"
	kindEndpoints      = "Endpoints"
	kindPDB            = "PodDisruptionBudget"
)

// gcNode is one stored object, of any kind, as the garbage collector sees it.
type gcNode struct {
	obj metav1.Object
	// modified records and publishes a change made to obj.
	modified func()
	// remove drops obj from its store and tears down what hangs off it. It is
	// nil for a kind the collector never deletes.
	remove func()
}

// nodeLocked returns the stored object ref names. Callers hold s.mu.
func (s *ClusterState) nodeLocked(ref objRef) (gcNode, bool) {
	key := ref.namespace + "/" + ref.name

	switch ref.kind {
	case schema.GroupKind{Kind: kindNamespace}:
		ns, ok := s.namespaces[ref.name]

		return gcNode{obj: ns}, ok
	case schema.GroupKind{Kind: kindConfigMap}:
		return typedNode(s, ref, s.configMaps, key, s.wConfigMaps, s.quotaRelease(kindConfigMap, "configmaps"))
	case schema.GroupKind{Kind: kindSecret}:
		return typedNode(s, ref, s.secrets, key, s.wSecrets, s.quotaRelease(kindSecret, "secrets"))
	case schema.GroupKind{Kind: kindServiceAccount}:
		return typedNode(s, ref, s.serviceAccounts, key, s.wServiceAccounts,
			s.quotaRelease(kindServiceAccount, "serviceaccounts"))
	case schema.GroupKind{Kind: kindService}:
		return typedNode(s, ref, s.services, key, s.wServices, s.serviceRemoved)
	case schema.GroupKind{Kind: kindEndpoints}:
		return typedNode(s, ref, s.endpoints, key, s.wEndpoints, s.quotaRelease(kindEndpoints, resourceEndpoints))
	case schema.GroupKind{Kind: kindPod}:
		return typedNode(s, ref, s.pods, key, s.wPods, s.podRemoved)
	case schema.GroupKind{Group: apiGroupApps, Kind: hpaTargetKindDeployment}:
		return typedNode(s, ref, s.deployments, key, s.wDeployments,
			s.quotaRelease(hpaTargetKindDeployment, resourceDeployments))
	case schema.GroupKind{Group: apiGroupPolicy, Kind: kindPDB}:
		return s.pdbNode(ref, key)
	default:
		return s.registryNode(ref, key)
	}
}

func typedNode[V any, P deepCopier[V]](
	s *ClusterState, ref objRef, items map[string]P, key string, watch *broadcaster, removed func(metav1.Object),
) (gcNode, bool) {
	obj, ok := items[key]
	if !ok {
		return gcNode{}, false
	}

	return gcNode{
		obj: obj,
		modified: func() {
			obj.SetResourceVersion(s.nextClusterRVLocked())
			watch.publish(EventModified, ref.namespace, *obj.DeepCopy())
		},
		remove: func() {
			delete(items, key)
			watch.publish(EventDeleted, ref.namespace, *obj.DeepCopy())

			if removed != nil {
				removed(obj)
			}
		},
	}, true
}

// pdbNode is typedNode for PodDisruptionBudgets, which have no watch.
func (s *ClusterState) pdbNode(ref objRef, key string) (gcNode, bool) {
	pdb, ok := s.pdbs[key]
	if !ok {
		return gcNode{}, false
	}

	return gcNode{
		obj: pdb,
		modified: func() {
			pdb.ResourceVersion = s.nextClusterRVLocked()
			s.gc.observe(EventModified, ref, pdb)
		},
		remove: func() {
			delete(s.pdbs, key)
			s.gc.observe(EventDeleted, ref, pdb)
			s.releaseQuotaLocked(ref.namespace, kindPDB, "poddisruptionbudgets")
		},
	}, true
}

func (s *ClusterState) registryNode(ref objRef, key string) (gcNode, bool) {
	st := s.reg.storeForKind(ref.kind)
	if st == nil {
		return gcNode{}, false
	}

	obj, ok := st.items[key]
	if !ok {
		return gcNode{}, false
	}

	return gcNode{
		obj: obj,
		modified: func() {
			s.stampRegistryRVLocked(obj)
			st.watch.publish(EventModified, ref.namespace, *obj.DeepCopy())
		},
		remove: func() {
			s.stampRegistryRVLocked(obj)
			delete(st.items, key)
			st.watch.publish(EventDeleted, ref.namespace, *obj.DeepCopy())

			if st.def.onDelete != nil {
				st.def.onDelete(s, obj)
			}

			s.releaseQuotaLocked(ref.namespace, st.def.kind, st.def.plural)
		},
	}, true
}

// storeForKind returns a store serving kind (any of its versions), or nil.
func (r *registry) storeForKind(kind schema.GroupKind) *registryStore {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, st := range r.stores {
		if st.def.group == kind.Group && st.def.kind == kind.Kind {
			return st
		}
	}

	return nil
}

func (s *ClusterState) quotaRelease(kind, plural string) func(metav1.Object) {
	return func(obj metav1.Object) { s.releaseQuotaLocked(obj.GetNamespace(), kind, plural) }
}

func (s *ClusterState) podRemoved(obj metav1.Object) {
	s.resyncEndpointsForNamespaceLocked(obj.GetNamespace())
	s.releaseQuotaLocked(obj.GetNamespace(), kindPod, resourcePods)
}

func (s *ClusterState) serviceRemoved(obj metav1.Object) {
	key := endpointsKey(obj.GetNamespace(), obj.GetName())
	if ep, ok := s.endpoints[key]; ok {
		delete(s.endpoints, key)
		s.wEndpoints.publish(EventDeleted, obj.GetNamespace(), *ep.DeepCopy())
		s.releaseQuotaLocked(obj.GetNamespace(), kindEndpoints, resourceEndpoints)
	}

	s.releaseQuotaLocked(obj.GetNamespace(), kindService, "services")
}

// ownerKind reports whether the emulator serves kind, and if it is namespaced.
func (s *ClusterState) ownerKind(kind schema.GroupKind) (known, namespaced bool) {
	switch kind {
	case schema.GroupKind{Kind: kindNamespace}:
		return true, false
	case schema.GroupKind{Kind: kindConfigMap}, schema.GroupKind{Kind: kindSecret},
		schema.GroupKind{Kind: kindServiceAccount}, schema.GroupKind{Kind: kindService},
		schema.GroupKind{Kind: kindEndpoints}, schema.GroupKind{Kind: kindPod},
		schema.GroupKind{Group: apiGroupApps, Kind: hpaTargetKindDeployment},
		schema.GroupKind{Group: apiGroupPolicy, Kind: kindPDB}:
		return true, true
	}

	if st := s.reg.storeForKind(kind); st != nil {
		return true, st.def.namespaced
	}

	return false, false
}

func refKind(ref *metav1.OwnerReference) schema.GroupKind {
	gv, err := schema.ParseGroupVersion(ref.APIVersion)
	if err != nil {
		return schema.GroupKind{}
	}

	return schema.GroupKind{Group: gv.Group, Kind: ref.Kind}
}

// unresolvableLocked reports a reference no lookup can follow: a cluster-scoped
// dependent naming a namespaced owner. Upstream keeps such an object.
func (s *ClusterState) unresolvableLocked(ref *metav1.OwnerReference, namespace string) bool {
	_, namespaced := s.ownerKind(refKind(ref))

	return namespaced && namespace == ""
}

// ownerLocked resolves ref, held by an object in namespace. solid is false only
// when the owner is known to be gone; owner is nil when there is nothing to
// look at. UIDs in gone are gone whatever kind the reference names.
func (s *ClusterState) ownerLocked(
	ref *metav1.OwnerReference, namespace string, gone map[types.UID]bool,
) (owner metav1.Object, solid bool) {
	kind := refKind(ref)
	known, namespaced := s.ownerKind(kind)

	switch {
	case s.unresolvableLocked(ref, namespace):
		return nil, true
	case gone[ref.UID]:
		return nil, false
	case !known || ref.UID == "":
		return nil, true
	}

	if !namespaced {
		namespace = ""
	}

	n, ok := s.nodeLocked(objRef{kind: kind, namespace: namespace, name: ref.Name})
	if !ok || n.obj.GetUID() != ref.UID {
		return nil, false
	}

	return n.obj, true
}

// collectGarbageLocked deletes the objects left without an owner by the changes
// recorded since the last run, following the chain down, and reports whether
// anything changed. UIDs in deleted are treated as gone. Callers hold s.mu.
func (s *ClusterState) collectGarbageLocked(deleted ...types.UID) bool {
	for _, uid := range deleted {
		s.gc.queue(uid)
	}

	gone := map[types.UID]bool{}
	changed := false

	for {
		refs := s.gc.take(gone)
		if len(refs) == 0 {
			return changed
		}

		for _, ref := range refs {
			changed = s.collectOneLocked(ref, gone) || changed
		}
	}
}

// collectOneLocked deletes one dependent, or drops its dangling references.
func (s *ClusterState) collectOneLocked(ref objRef, gone map[types.UID]bool) bool {
	n, ok := s.nodeLocked(ref)
	if !ok || n.remove == nil {
		return false
	}

	refs := n.obj.GetOwnerReferences()
	solid := slices.DeleteFunc(slices.Clone(refs), func(owner metav1.OwnerReference) bool {
		_, ok := s.ownerLocked(&owner, ref.namespace, gone)

		return !ok
	})

	switch {
	case len(solid) == len(refs):
		return false
	case len(solid) > 0:
		n.obj.SetOwnerReferences(solid)
		n.modified()
	case n.obj.GetDeletionTimestamp() != nil:
		return false
	default:
		uid := n.obj.GetUID()

		if s.deleteNodeLocked(&n) {
			gone[uid] = true
		}
	}

	return true
}

// deleteNodeLocked deletes a dependent, holding it Terminating while it has
// finalizers. It reports whether the object is gone. Callers hold s.mu.
func (s *ClusterState) deleteNodeLocked(n *gcNode) bool {
	if len(n.obj.GetFinalizers()) == 0 {
		n.remove()

		return true
	}

	now := s.now()
	n.obj.SetDeletionTimestamp(&now)
	n.obj.SetDeletionGracePeriodSeconds(new(int64))
	n.modified()

	return false
}

// collectPendingGarbage runs the collector if a write left it anything to check.
func (s *ClusterState) collectPendingGarbage() bool {
	if !s.gc.hasPending() {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.collectGarbageLocked()
}
