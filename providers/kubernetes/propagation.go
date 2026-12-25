package kubernetes

import (
	"context"
	"net/http"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	s.propagateLocked(&opts, group, kind, obj)
}

// propagateLocked is applyPropagationLocked for the engine's DeleteOptions.
// Callers hold s.mu.
func (s *ClusterState) propagateLocked(opts *metav1.DeleteOptions, group, kind string, obj metav1.Object) {
	policy := propagationFor(opts, group, kind, obj.GetFinalizers())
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

// dependentsLocked returns the objects referencing owner, Pods first. A
// cluster-scoped object naming a namespaced owner is not one of them.
func (s *ClusterState) dependentsLocked(owner types.UID) []dependent {
	var pods, others []dependent

	for _, ref := range s.gc.dependentsOf(owner) {
		n, ok := s.nodeLocked(ref)
		if !ok || n.remove == nil {
			continue
		}

		for _, held := range n.obj.GetOwnerReferences() {
			if held.UID != owner || s.unresolvableLocked(&held, ref.namespace) {
				continue
			}

			d := dependent{gcNode: n, namespace: ref.namespace, blocks: held.BlockOwnerDeletion != nil && *held.BlockOwnerDeletion}
			if _, isPod := n.obj.(*corev1.Pod); isPod {
				pods = append(pods, d)
			} else {
				others = append(others, d)
			}

			break
		}
	}

	return append(pods, others...)
}

// dependent is an object referencing an owner.
type dependent struct {
	gcNode
	namespace string
	// blocks is set when the reference holds up a Foreground delete.
	blocks bool
}

// orphanDependentsLocked removes every reference to owner, so the cascade that
// follows the owner's deletion leaves its dependents. Callers hold s.mu.
func (s *ClusterState) orphanDependentsLocked(owner types.UID) {
	for _, d := range s.dependentsLocked(owner) {
		dropOwner(&d.gcNode, owner)
	}
}

func dropOwner(n *gcNode, owner types.UID) {
	n.obj.SetOwnerReferences(slices.DeleteFunc(slices.Clone(n.obj.GetOwnerReferences()),
		func(ref metav1.OwnerReference) bool { return ref.UID == owner }))
	n.modified()
}

// hasDependentsLocked reports whether anything references owner; with
// blockingOnly, only references that hold up a Foreground delete count.
// Callers hold s.mu.
func (s *ClusterState) hasDependentsLocked(owner types.UID, blockingOnly bool) bool {
	var cycle map[types.UID]bool
	if blockingOnly {
		cycle = s.ancestorsLocked(owner)
	}

	// A dependent that also owns the owner, directly or not, cannot hold it up:
	// each would wait for the other for ever.
	return slices.ContainsFunc(s.dependentsLocked(owner), func(d dependent) bool {
		return !cycle[d.obj.GetUID()] && (!blockingOnly || d.blocks)
	})
}

// ancestorsLocked returns start and everything that owns it, transitively.
func (s *ClusterState) ancestorsLocked(start types.UID) map[types.UID]bool {
	seen := map[types.UID]bool{start: true}

	for queue := []types.UID{start}; len(queue) > 0; queue = queue[1:] {
		for _, uid := range s.gc.ownersOf(queue[0]) {
			if !seen[uid] {
				seen[uid] = true

				queue = append(queue, uid)
			}
		}
	}

	return seen
}

// deleteDependentsLocked starts deleting owner's dependents. One with another
// owner that is staying only lets go of this one, and one with dependents of
// its own is deleted in the foreground too. It reports whether it changed
// anything. Callers hold s.mu.
func (s *ClusterState) deleteDependentsLocked(owner types.UID) bool {
	started := false

	for _, d := range s.dependentsLocked(owner) {
		if d.obj.GetDeletionTimestamp() != nil {
			continue
		}

		s.deleteDependentLocked(&d, owner)

		started = true
	}

	return started
}

func (s *ClusterState) deleteDependentLocked(d *dependent, owner types.UID) {
	staying := func(ref metav1.OwnerReference) bool {
		obj, solid := s.ownerLocked(&ref, d.namespace, nil)

		return solid && (obj == nil || !waitingOnDependents(obj))
	}

	if slices.ContainsFunc(d.obj.GetOwnerReferences(), staying) {
		dropOwner(&d.gcNode, owner)

		return
	}

	if pod, ok := d.obj.(*corev1.Pod); ok {
		s.deletePodLocked(pod)

		return
	}

	if s.hasDependentsLocked(d.obj.GetUID(), false) {
		d.obj.SetFinalizers(append(d.obj.GetFinalizers(), metav1.FinalizerDeleteDependents))
		s.foregroundMayPend.Store(true)
	}

	s.deleteNodeLocked(&d.gcNode)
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
	opts := metav1.DeleteOptions{PropagationPolicy: &background, Preconditions: &metav1.Preconditions{UID: &owner.uid}}

	if st := s.reg.lookup(&owner.route); st != nil && s.typedHandler(owner.route.Resource) == nil {
		route := &owner.route
		_, _ = s.doRegistry(st, &Request{
			Verb: VerbDelete, Group: route.APIGroup, Version: route.APIVersion, Resource: route.Resource,
			Namespace: route.Namespace, Name: route.Name, Options: Options{Delete: opts},
		})

		return
	}

	ctx := WithDeleteOptions(context.Background(), &opts, nil)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "/", http.NoBody)
	if err != nil {
		return
	}

	s.dispatchInternal(req, &owner.route)
}
