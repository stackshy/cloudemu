package kubernetes

import (
	"fmt"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

// Deployment → ReplicaSet → Pod interposition. Real Deployments don't own Pods
// directly: they own a ReplicaSet per pod-template revision, and the ReplicaSet
// owns the Pods. Materializing the intermediate ReplicaSet makes `kubectl get
// rs` and owner-reference-walking operators behave like a real cluster, and a
// pod-template change becomes a new ReplicaSet (a real rolling update) rather
// than an in-place pod swap. Cascade GC already walks Deployment→RS→Pod, so
// deletion needs no change.

// syncDeploymentReplicaSetLocked reconciles the Deployment's current-revision
// ReplicaSet (creating or promoting it), scales every older revision to zero and
// keeps up to spec.revisionHistoryLimit of them for `kubectl rollout undo`,
// materializes the current ReplicaSet's Pods, and returns the materialized
// replica count and how many are actually Running. Callers hold s.mu.
func (s *ClusterState) syncDeploymentReplicaSetLocked(dep *appsv1.Deployment, desired int) (total, ready int32) {
	st := s.reg.getStore(apiGroupApps, "v1", "replicasets")
	if st == nil {
		// Registry unavailable (should not happen): fall back to direct ownership.
		tot, rdy := s.syncScaledPods(dep.Namespace, dep.Name, deploymentOwnerRef(dep), dep.Spec.Template, desired)

		return clampInt32(tot), clampInt32(rdy)
	}

	rsName := dep.Name + "-" + podTemplateHash(dep.Spec.Template)

	rs := s.upsertDeploymentRSLocked(st, dep, rsName, desired)
	if rs == nil {
		return 0, 0
	}

	setDeploymentRevision(dep, rs, s.ownedReplicaSetsLocked(st, dep))

	reconcileReplicaSet(s, rs)
	s.stampRegistryRVLocked(rs)
	st.watch.publish(EventModified, rs.GetNamespace(), *rs.DeepCopy())

	s.retireOldDeploymentRSLocked(st, dep, rsName)

	tot, _, _ := unstructured.NestedInt64(rs.Object, "status", "replicas")
	rdy, _, _ := unstructured.NestedInt64(rs.Object, "status", "readyReplicas")

	return clampInt32(int(tot)), clampInt32(int(rdy))
}

// upsertDeploymentRSLocked creates or updates the current-revision ReplicaSet,
// returning the stored object (or nil if it couldn't be built). An existing one
// (a rollback to an older template) is scaled back up.
func (s *ClusterState) upsertDeploymentRSLocked(
	st *registryStore, dep *appsv1.Deployment, rsName string, desired int,
) *unstructured.Unstructured {
	key := objKey(dep.Namespace, rsName)

	if existing, ok := st.items[key]; ok {
		// A rollback brings back a ReplicaSet that isn't the current revision; a
		// plain scale of the current one is covered by the replica-count event.
		if cur := dep.Annotations[annRevision]; cur != "" && desired > 0 &&
			strconv.FormatInt(revisionOf(existing), 10) != cur {
			s.recordEventLocked(ownerReferenceForMeta(apiVersionAppsV1, hpaTargetKindDeployment, &dep.ObjectMeta),
				"ScalingReplicaSet", fmt.Sprintf("Scaled up replica set %s to %d", rsName, desired))
		}

		_ = unstructured.SetNestedField(existing.Object, int64(desired), "spec", "replicas")
		setRSDesiredReplicas(existing, desired)

		return existing
	}

	rs, err := buildDeploymentRSObject(dep, rsName, desired)
	if err != nil {
		return nil
	}

	rs.SetUID(types.UID(newUID()))
	rs.SetCreationTimestamp(s.now())

	// A new ReplicaSet next to existing ones is a rollout; the first one is
	// covered by the Deployment's own replica-count event.
	if len(s.ownedReplicaSetsLocked(st, dep)) > 0 {
		s.recordEventLocked(ownerReferenceForMeta(apiVersionAppsV1, hpaTargetKindDeployment, &dep.ObjectMeta),
			"ScalingReplicaSet", fmt.Sprintf("Scaled up replica set %s to %d", rsName, desired))
	}

	st.items[key] = rs
	st.watch.publish(EventAdded, rs.GetNamespace(), *rs.DeepCopy())

	return rs
}

// ownedReplicaSetsLocked returns the ReplicaSets dep controls.
func (*ClusterState) ownedReplicaSetsLocked(st *registryStore, dep *appsv1.Deployment) []*unstructured.Unstructured {
	var owned []*unstructured.Unstructured

	for _, rs := range st.items {
		if rs.GetNamespace() == dep.Namespace && ownedBy(rs.GetOwnerReferences(), dep.UID) {
			owned = append(owned, rs)
		}
	}

	return owned
}

// retireOldDeploymentRSLocked scales every ReplicaSet dep owns other than the
// current one to zero (its Pods go with it) and deletes the oldest of them
// beyond spec.revisionHistoryLimit, as the upstream deployment controller does.
func (s *ClusterState) retireOldDeploymentRSLocked(st *registryStore, dep *appsv1.Deployment, keepName string) {
	var old []*unstructured.Unstructured

	for _, rs := range s.ownedReplicaSetsLocked(st, dep) {
		if rs.GetName() == keepName {
			continue
		}

		old = append(old, rs)

		replicas, _, _ := unstructured.NestedInt64(rs.Object, "spec", "replicas")
		if replicas == 0 {
			continue
		}

		_ = unstructured.SetNestedField(rs.Object, int64(0), "spec", "replicas")
		setRSDesiredReplicas(rs, 0)
		s.recordEventLocked(ownerReferenceForMeta(apiVersionAppsV1, hpaTargetKindDeployment, &dep.ObjectMeta),
			"ScalingReplicaSet", fmt.Sprintf("Scaled down replica set %s to 0 from %d", rs.GetName(), replicas))
		reconcileReplicaSet(s, rs)
		s.stampRegistryRVLocked(rs)
		st.watch.publish(EventModified, rs.GetNamespace(), *rs.DeepCopy())
	}

	limit := revisionHistoryLimit(dep)
	if len(old) <= limit {
		return
	}

	sortByRevision(old)

	for _, rs := range old[:len(old)-limit] {
		s.stampRegistryRVLocked(rs)
		delete(st.items, objKey(rs.GetNamespace(), rs.GetName()))
		s.collectGarbageLocked(rs.GetUID())
		st.watch.publish(EventDeleted, rs.GetNamespace(), *rs.DeepCopy())
	}
}

// buildDeploymentRSObject renders a ReplicaSet unstructured from a Deployment's
// template + selector, owned (controller) by the Deployment.
func buildDeploymentRSObject(dep *appsv1.Deployment, rsName string, desired int) (*unstructured.Unstructured, error) {
	tmpl, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&dep.Spec.Template)
	if err != nil {
		return nil, err
	}

	var selector map[string]any
	if dep.Spec.Selector != nil {
		selector, _ = runtime.DefaultUnstructuredConverter.ToUnstructured(dep.Spec.Selector)
	}

	rs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "ReplicaSet",
		"metadata": map[string]any{
			"name":      rsName,
			"namespace": dep.Namespace,
			"labels":    rsLabels(dep),
		},
		"spec": map[string]any{
			"replicas": int64(desired),
			"selector": selector,
			"template": tmpl,
		},
	}}
	rs.SetOwnerReferences([]metav1.OwnerReference{deploymentOwnerRef(dep)})
	setRSDesiredReplicas(rs, desired)

	return rs, nil
}

func deploymentOwnerRef(dep *appsv1.Deployment) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion: "apps/v1", Kind: "Deployment", Name: dep.Name, UID: dep.UID,
		Controller: boolPtr(true), BlockOwnerDeletion: boolPtr(true),
	}
}

// clampInt32 narrows a reconciled count (already bounded by maxReconciledPods) to
// int32 for the status fields.
func clampInt32(n int) int32 {
	if n < 0 {
		return 0
	}

	if n > maxReconciledPods {
		return maxReconciledPods
	}

	return int32(n)
}
