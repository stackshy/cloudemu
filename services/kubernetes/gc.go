package kubernetes

import (
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// The garbage collector. An object whose owners are all gone is deleted in the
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
	// pod is set for Pods, which dependents' deletion stages differently.
	pod bool
	// modified records and publishes a change made to obj.
	modified func()
	// remove drops obj from its store and tears down what hangs off it.
	remove func()
}

// objectsLocked lists every stored object that can own or be owned. Callers
// hold s.mu.
func (s *ClusterState) objectsLocked() []gcNode {
	var out []gcNode

	out = appendTypedNodes(s, out, s.configMaps, s.wConfigMaps, s.quotaRelease("ConfigMap", "configmaps"))
	out = appendTypedNodes(s, out, s.secrets, s.wSecrets, s.quotaRelease("Secret", "secrets"))
	out = appendTypedNodes(s, out, s.serviceAccounts, s.wServiceAccounts, s.quotaRelease("ServiceAccount", "serviceaccounts"))
	out = appendTypedNodes(s, out, s.services, s.wServices, s.serviceRemoved)
	out = appendTypedNodes(s, out, s.deployments, s.wDeployments, s.quotaRelease("Deployment", resourceDeployments))
	out = appendTypedNodes(s, out, s.endpoints, s.wEndpoints, nil)
	out = appendTypedNodes(s, out, s.pdbs, nil, s.quotaRelease("PodDisruptionBudget", "poddisruptionbudgets"))

	first := len(out)
	out = appendTypedNodes(s, out, s.pods, s.wPods, s.podRemoved)

	for i := first; i < len(out); i++ {
		out[i].pod = true
	}

	return s.appendRegistryNodes(out)
}

func appendTypedNodes[V any, P deepCopier[V]](
	s *ClusterState, out []gcNode, items map[string]P, watch *broadcaster, removed func(metav1.Object),
) []gcNode {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	for _, key := range keys {
		obj := items[key]
		publish := func(event string) {
			if watch != nil {
				watch.publish(event, obj.GetNamespace(), *obj.DeepCopy())
			}
		}

		out = append(out, gcNode{
			obj: obj,
			modified: func() {
				obj.SetResourceVersion(s.nextClusterRVLocked())
				publish(EventModified)
			},
			remove: func() {
				if items[key] != obj {
					return
				}

				delete(items, key)
				publish(EventDeleted)

				if removed != nil {
					removed(obj)
				}
			},
		})
	}

	return out
}

func (s *ClusterState) appendRegistryNodes(out []gcNode) []gcNode {
	for _, st := range s.reg.stores {
		for key, obj := range st.items {
			out = append(out, gcNode{
				obj: obj,
				modified: func() {
					s.stampRegistryRVLocked(obj)
					st.watch.publish(EventModified, obj.GetNamespace(), *obj.DeepCopy())
				},
				remove: func() {
					if st.items[key] != obj {
						return
					}

					s.stampRegistryRVLocked(obj)
					delete(st.items, key)
					st.watch.publish(EventDeleted, obj.GetNamespace(), *obj.DeepCopy())

					if st.def.onDelete != nil {
						st.def.onDelete(s, obj)
					}

					s.releaseQuotaLocked(obj.GetNamespace(), st.def.kind, st.def.plural)
				},
			})
		}
	}

	return out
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
	}

	s.releaseQuotaLocked(obj.GetNamespace(), "Service", "services")
}

// ownerKindsLocked is the set of kinds whose objects the emulator stores.
func (s *ClusterState) ownerKindsLocked() map[schema.GroupKind]bool {
	kinds := map[schema.GroupKind]bool{}

	for _, kind := range []string{kindNamespace, kindConfigMap, kindSecret, kindServiceAccount, kindService, kindPod, kindEndpoints} {
		kinds[schema.GroupKind{Kind: kind}] = true
	}

	kinds[schema.GroupKind{Group: apiGroupApps, Kind: hpaTargetKindDeployment}] = true
	kinds[schema.GroupKind{Group: apiGroupPolicy, Kind: kindPDB}] = true

	for _, st := range s.reg.stores {
		kinds[schema.GroupKind{Group: st.def.group, Kind: st.def.kind}] = true
	}

	return kinds
}

// ownerIndex answers whether an owner reference still resolves.
type ownerIndex struct {
	// namespaces maps each live UID to its namespace ("" if cluster-scoped).
	namespaces map[types.UID]string
	kinds      map[schema.GroupKind]bool
	// deleted holds UIDs known to be gone, whatever kind the reference names.
	deleted map[types.UID]bool
}

func (s *ClusterState) ownerIndexLocked(nodes []gcNode, deleted map[types.UID]bool) *ownerIndex {
	idx := &ownerIndex{namespaces: map[types.UID]string{}, kinds: s.ownerKindsLocked(), deleted: deleted}

	for _, ns := range s.namespaces {
		idx.namespaces[ns.UID] = ""
	}

	for _, n := range nodes {
		idx.namespaces[n.obj.GetUID()] = n.obj.GetNamespace()
	}

	return idx
}

// solid reports whether ref, held by an object in namespace, has its owner.
func (idx *ownerIndex) solid(ref *metav1.OwnerReference, namespace string) bool {
	if idx.deleted[ref.UID] {
		return false
	}

	if ns, ok := idx.namespaces[ref.UID]; ok {
		return ns == "" || ns == namespace
	}

	gv, err := schema.ParseGroupVersion(ref.APIVersion)

	return ref.UID == "" || err != nil || !idx.kinds[schema.GroupKind{Group: gv.Group, Kind: ref.Kind}]
}

// collectGarbageLocked deletes every object left without an owner, following
// the chain down, and reports whether anything changed. UIDs in deleted are
// treated as gone. Callers hold s.mu.
func (s *ClusterState) collectGarbageLocked(deleted ...types.UID) bool {
	gone := make(map[types.UID]bool, len(deleted))
	for _, uid := range deleted {
		gone[uid] = true
	}

	changed := false
	for s.sweepLocked(gone) {
		changed = true
	}

	return changed
}

// sweepLocked makes one collection pass over the dependents.
func (s *ClusterState) sweepLocked(gone map[types.UID]bool) bool {
	nodes := s.objectsLocked()
	if !slices.ContainsFunc(nodes, func(n gcNode) bool { return len(n.obj.GetOwnerReferences()) > 0 }) {
		return false
	}

	idx := s.ownerIndexLocked(nodes, gone)
	changed := false

	for i := range nodes {
		n := &nodes[i]
		refs := n.obj.GetOwnerReferences()
		solid := slices.DeleteFunc(slices.Clone(refs), func(ref metav1.OwnerReference) bool {
			return !idx.solid(&ref, n.obj.GetNamespace())
		})

		switch {
		case len(solid) == len(refs):
		case len(solid) > 0:
			n.obj.SetOwnerReferences(solid)
			n.modified()

			changed = true
		case n.obj.GetDeletionTimestamp() == nil:
			gone[n.obj.GetUID()] = s.deleteNodeLocked(n)
			changed = true
		}
	}

	return changed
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

// collectPendingGarbage runs the collector after a write.
func (s *ClusterState) collectPendingGarbage() bool {
	if !s.gcMayPend.Swap(false) {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.collectGarbageLocked()
}
