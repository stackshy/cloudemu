package kubernetes

import (
	"context"
	"net/http"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const kindJob = "Job"

// Deletion propagation. Background removes the owner and lets the cascade
// follow, Orphan first drops the dependents' references to it, and Foreground
// holds the owner behind the foregroundDeletion finalizer until the dependents
// that block it are gone.

// propagationFor resolves the policy of a delete as the apiserver does: the
// request's, else the one a finalizer already records, else the kind's default
// (Orphan for batch/v1 Jobs, Background for the rest).
//
//nolint:staticcheck // SA1019: the apiserver still honors orphanDependents.
func propagationFor(opts *metav1.DeleteOptions, group, kind string, finalizers []string) metav1.DeletionPropagation {
	switch {
	case opts.OrphanDependents != nil && *opts.OrphanDependents:
		return metav1.DeletePropagationOrphan
	case opts.OrphanDependents != nil:
		return metav1.DeletePropagationBackground
	case opts.PropagationPolicy != nil:
		return *opts.PropagationPolicy
	case slices.Contains(finalizers, metav1.FinalizerDeleteDependents):
		return metav1.DeletePropagationForeground
	case slices.Contains(finalizers, metav1.FinalizerOrphanDependents), group == apiGroupBatch && kind == kindJob:
		return metav1.DeletePropagationOrphan
	default:
		return metav1.DeletePropagationBackground
	}
}

// applyPropagationLocked prepares obj for deletion under the request's policy.
// It runs before the finalizer check, which then keeps a Foreground owner.
// Callers hold s.mu.
func (s *ClusterState) applyPropagationLocked(r *http.Request, group, kind string, obj metav1.Object) {
	opts := deleteOptionsFrom(r)
	policy := propagationFor(&opts, group, kind, obj.GetFinalizers())
	finalizers := slices.DeleteFunc(slices.Clone(obj.GetFinalizers()), isGCFinalizer)

	switch policy {
	case metav1.DeletePropagationOrphan:
		s.orphanDependentsLocked(obj.GetUID())
	case metav1.DeletePropagationForeground:
		finalizers = append(finalizers, metav1.FinalizerDeleteDependents)

		s.foregroundMayPend.Store(true)
	case metav1.DeletePropagationBackground:
	}

	obj.SetFinalizers(finalizers)
}

func isGCFinalizer(f string) bool {
	return f == metav1.FinalizerDeleteDependents || f == metav1.FinalizerOrphanDependents
}

// orphanDependentsLocked removes every reference to owner, so the cascade that
// follows the owner's deletion leaves its dependents. Callers hold s.mu.
func (s *ClusterState) orphanDependentsLocked(owner types.UID) {
	without := func(refs []metav1.OwnerReference) []metav1.OwnerReference {
		return slices.DeleteFunc(slices.Clone(refs), func(ref metav1.OwnerReference) bool { return ref.UID == owner })
	}

	for _, st := range s.reg.stores {
		for _, obj := range st.items {
			if ownedBy(obj.GetOwnerReferences(), owner) {
				obj.SetOwnerReferences(without(obj.GetOwnerReferences()))
				s.stampRegistryRVLocked(obj)
				st.watch.publish(EventModified, obj.GetNamespace(), *obj.DeepCopy())
			}
		}
	}

	for _, key := range s.sortedPodKeysLocked() {
		if pod := s.pods[key]; ownedBy(pod.OwnerReferences, owner) {
			pod.OwnerReferences = without(pod.OwnerReferences)
			pod.ResourceVersion = s.nextClusterRVLocked()
			s.wPods.publish(EventModified, pod.Namespace, *pod.DeepCopy())
		}
	}
}

// hasDependentsLocked reports whether anything references owner; with
// blockingOnly, only references that hold up a Foreground delete count.
// Callers hold s.mu.
func (s *ClusterState) hasDependentsLocked(owner types.UID, blockingOnly bool) bool {
	var cycle map[types.UID]bool
	if blockingOnly {
		cycle = s.ancestorsLocked(owner)
	}

	match := func(ref metav1.OwnerReference) bool {
		return ref.UID == owner && (!blockingOnly || ref.BlockOwnerDeletion != nil && *ref.BlockOwnerDeletion)
	}
	// A dependent that also owns the owner, directly or not, cannot hold it up:
	// each would wait for the other for ever.
	holds := func(obj metav1.Object) bool {
		return !cycle[obj.GetUID()] && slices.ContainsFunc(obj.GetOwnerReferences(), match)
	}

	return s.anyDependentLocked(holds)
}

// anyDependentLocked reports whether a registry object or Pod satisfies match.
func (s *ClusterState) anyDependentLocked(match func(metav1.Object) bool) bool {
	for _, st := range s.reg.stores {
		for _, obj := range st.items {
			if match(obj) {
				return true
			}
		}
	}

	for _, pod := range s.pods {
		if match(pod) {
			return true
		}
	}

	return false
}

// ancestorsLocked returns start and everything that owns it, transitively.
func (s *ClusterState) ancestorsLocked(start types.UID) map[types.UID]bool {
	refs := map[types.UID][]metav1.OwnerReference{}

	for _, st := range s.reg.stores {
		for _, obj := range st.items {
			refs[obj.GetUID()] = obj.GetOwnerReferences()
		}
	}

	for _, pod := range s.pods {
		refs[pod.UID] = pod.OwnerReferences
	}

	seen := map[types.UID]bool{start: true}

	for queue := []types.UID{start}; len(queue) > 0; queue = queue[1:] {
		for _, ref := range refs[queue[0]] {
			if !seen[ref.UID] {
				seen[ref.UID] = true

				queue = append(queue, ref.UID)
			}
		}
	}

	return seen
}

// deleteDependentsLocked starts deleting owner's dependents, Pods first. One
// with dependents of its own is deleted in the foreground too. It reports
// whether it started any. Callers hold s.mu.
func (s *ClusterState) deleteDependentsLocked(owner types.UID) bool {
	started := false

	for _, key := range s.sortedPodKeysLocked() {
		if pod, ok := s.pods[key]; ok && pod.DeletionTimestamp == nil && ownedBy(pod.OwnerReferences, owner) {
			s.deletePodLocked(pod)

			started = true
		}
	}

	for _, st := range s.reg.stores {
		for key, obj := range st.items {
			if obj.GetDeletionTimestamp() == nil && ownedBy(obj.GetOwnerReferences(), owner) {
				s.deleteDependentLocked(st, key, obj)

				started = true
			}
		}
	}

	return started
}

func (s *ClusterState) deleteDependentLocked(st *registryStore, key string, obj *unstructured.Unstructured) {
	if s.hasDependentsLocked(obj.GetUID(), false) {
		obj.SetFinalizers(append(obj.GetFinalizers(), metav1.FinalizerDeleteDependents))
		s.foregroundMayPend.Store(true)
	}

	s.reapRegistryObjectLocked(st, key, obj)
}

// foregroundOwner is an object waiting on its dependents, with the route that
// deletes it once they are gone.
type foregroundOwner struct {
	obj   metav1.Object
	route Route
}

func waitingOnDependents(obj metav1.Object) bool {
	return obj.GetDeletionTimestamp() != nil && slices.Contains(obj.GetFinalizers(), metav1.FinalizerDeleteDependents)
}

func appendWaiting[P metav1.Object](out []foregroundOwner, items map[string]P, group, resource string) []foregroundOwner {
	for _, obj := range items {
		if waitingOnDependents(obj) {
			out = append(out, foregroundOwner{obj, Route{
				APIGroup: group, APIVersion: apiVersionV1, Resource: resource,
				Namespace: obj.GetNamespace(), Name: obj.GetName(),
			}})
		}
	}

	return out
}

func (s *ClusterState) foregroundOwnersLocked() []foregroundOwner {
	var out []foregroundOwner

	out = appendWaiting(out, s.deployments, apiGroupApps, resourceDeployments)
	out = appendWaiting(out, s.pods, "", resourcePods)
	out = appendWaiting(out, s.configMaps, "", "configmaps")
	out = appendWaiting(out, s.secrets, "", "secrets")
	out = appendWaiting(out, s.services, "", "services")
	out = appendWaiting(out, s.serviceAccounts, "", "serviceaccounts")
	out = appendWaiting(out, s.pdbs, apiGroupPolicy, "poddisruptionbudgets")

	for _, st := range s.reg.stores {
		for _, obj := range st.items {
			if waitingOnDependents(obj) {
				out = append(out, foregroundOwner{obj, Route{
					APIGroup: st.def.group, APIVersion: st.def.version, Resource: st.def.plural,
					Namespace: obj.GetNamespace(), Name: obj.GetName(),
				}})
			}
		}
	}

	return out
}

// releasedOwner is an owner nothing blocks any more.
type releasedOwner struct {
	route Route
	uid   types.UID
}

// advanceForegroundLocked deletes the waiting owners' dependents and releases
// the owners that nothing blocks any more. Callers hold s.mu.
func (s *ClusterState) advanceForegroundLocked() (released []releasedOwner, progressed bool) {
	for _, owner := range s.foregroundOwnersLocked() {
		uid := owner.obj.GetUID()
		progressed = s.deleteDependentsLocked(uid) || progressed

		if s.hasDependentsLocked(uid, true) {
			continue
		}

		owner.obj.SetFinalizers(slices.DeleteFunc(slices.Clone(owner.obj.GetFinalizers()), isGCFinalizer))
		released = append(released, releasedOwner{owner.route, uid})
	}

	return released, progressed
}

// finishForeground runs Foreground deletes as far as they can go. A released
// owner is deleted through its own handler, so its teardown is the usual one.
func (s *ClusterState) finishForeground() bool {
	changed := false

	for s.foregroundMayPend.Load() {
		s.mu.Lock()
		released, progressed := s.advanceForegroundLocked()
		s.foregroundMayPend.Store(len(s.foregroundOwnersLocked()) > 0 || len(released) > 0)
		s.mu.Unlock()

		if len(released) == 0 && !progressed {
			return changed
		}

		changed = true

		for i := range released {
			s.deleteReleasedOwner(&released[i])
		}
	}

	return changed
}

// deleteReleasedOwner names the UID, so an object recreated under the same
// name in the meantime is left alone.
func (s *ClusterState) deleteReleasedOwner(owner *releasedOwner) {
	background := metav1.DeletePropagationBackground
	ctx := context.WithValue(context.Background(), deleteOptionsKey{}, metav1.DeleteOptions{
		PropagationPolicy: &background, Preconditions: &metav1.Preconditions{UID: &owner.uid},
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "/", http.NoBody)
	if err != nil {
		return
	}

	s.dispatchInternal(req, &owner.route)
}
