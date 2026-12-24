package kubernetes

import (
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// The disruption controller's arithmetic, computed on demand: it decides
// evictions and fills the PodDisruptionBudget status that is read back.

// disruptionCounts are the numbers a PodDisruptionBudget status reports.
type disruptionCounts struct {
	expected, healthy, desired, allowed int
}

// matchingPodsLocked returns the Pods pdb selects. Callers hold s.mu.
func (s *ClusterState) matchingPodsLocked(pdb *policyv1.PodDisruptionBudget) []*corev1.Pod {
	if pdb.Spec.Selector == nil {
		return nil
	}

	sel, err := metav1.LabelSelectorAsSelector(pdb.Spec.Selector)
	if err != nil {
		return nil
	}

	var out []*corev1.Pod

	for _, p := range s.pods {
		if p.Namespace == pdb.Namespace && sel.Matches(labels.Set(p.Labels)) {
			out = append(out, p)
		}
	}

	return out
}

// disruptionCountsLocked computes pdb's status as upstream does: currentHealthy
// counts the Ready Pods that are not terminating, and maxUnavailable or a
// percentage is taken of the owning controllers' scale, so a budget does not
// shrink as its Pods are evicted. Percentages round up. Callers hold s.mu.
func (s *ClusterState) disruptionCountsLocked(pdb *policyv1.PodDisruptionBudget) disruptionCounts {
	var c disruptionCounts

	pods := s.matchingPodsLocked(pdb)

	for _, p := range pods {
		if p.DeletionTimestamp == nil && podReady(p) {
			c.healthy++
		}
	}

	switch {
	case pdb.Spec.MaxUnavailable != nil:
		c.expected, c.desired = s.desiredHealthyLocked(pods, pdb.Spec.MaxUnavailable, true)
	case pdb.Spec.MinAvailable != nil && pdb.Spec.MinAvailable.Type == intstr.Int:
		c.expected, c.desired = len(pods), pdb.Spec.MinAvailable.IntValue()
	case pdb.Spec.MinAvailable != nil:
		c.expected, c.desired = s.desiredHealthyLocked(pods, pdb.Spec.MinAvailable, false)
	}

	if c.expected > 0 {
		c.allowed = max(c.healthy-c.desired, 0)
	}

	return c
}

// desiredHealthyLocked scales value against the controllers' replicas. A Pod
// whose controller has no scale fails safe: nothing is expected, so no
// disruption is allowed.
func (s *ClusterState) desiredHealthyLocked(
	pods []*corev1.Pod, value *intstr.IntOrString, isMaxUnavailable bool,
) (expected, desired int) {
	expected, ok := s.expectedScaleLocked(pods)
	if !ok {
		return 0, 0
	}

	n, err := intstr.GetScaledValueFromIntOrPercent(value, expected, true)
	if err != nil {
		return 0, 0
	}

	if isMaxUnavailable {
		return expected, max(expected-n, 0)
	}

	return expected, n
}

// expectedScaleLocked sums spec.replicas over the distinct controllers of
// pods. Pods with no controller are left out.
func (s *ClusterState) expectedScaleLocked(pods []*corev1.Pod) (int, bool) {
	scales := map[types.UID]int{}

	for _, p := range pods {
		ref := metav1.GetControllerOf(p)
		if ref == nil {
			continue
		}

		uid, replicas, ok := s.controllerScaleLocked(p.Namespace, ref)
		if !ok {
			return 0, false
		}

		scales[uid] = replicas
	}

	total := 0
	for _, n := range scales {
		total += n
	}

	return total, true
}

// controllerScaleLocked resolves a controller reference to its scale. A
// ReplicaSet run by a Deployment counts as the Deployment.
func (s *ClusterState) controllerScaleLocked(namespace string, ref *metav1.OwnerReference) (types.UID, int, bool) {
	if ref.Kind == hpaTargetKindDeployment {
		dep, ok := s.deployments[deploymentKey(namespace, ref.Name)]
		if !ok || dep.UID != ref.UID {
			return "", 0, false
		}

		replicas := 1
		if dep.Spec.Replicas != nil {
			replicas = int(*dep.Spec.Replicas)
		}

		return dep.UID, replicas, true
	}

	st, obj := s.controllerObjectLocked(namespace, ref)
	if obj == nil || !st.def.hasScale {
		return "", 0, false
	}

	if parent := metav1.GetControllerOf(obj); parent != nil && parent.Kind == hpaTargetKindDeployment {
		return s.controllerScaleLocked(namespace, parent)
	}

	replicas, found, _ := unstructured.NestedInt64(obj.Object, "spec", "replicas")
	if !found {
		replicas = 1
	}

	return obj.GetUID(), int(replicas), true
}

// controllerObjectLocked finds the registry object a controller reference names.
func (s *ClusterState) controllerObjectLocked(
	namespace string, ref *metav1.OwnerReference,
) (*registryStore, *unstructured.Unstructured) {
	for _, st := range s.reg.stores {
		if st.def.kind != ref.Kind || st.def.apiVersion() != ref.APIVersion {
			continue
		}

		if obj, ok := st.items[objKey(namespace, ref.Name)]; ok && obj.GetUID() == ref.UID {
			return st, obj
		}
	}

	return nil, nil
}

// refreshPDBStatusLocked brings pdb's status up to date. Callers hold s.mu.
func (s *ClusterState) refreshPDBStatusLocked(pdb *policyv1.PodDisruptionBudget) disruptionCounts {
	c := s.disruptionCountsLocked(pdb)
	updatePDBStatusLocked(pdb, c)

	return c
}
