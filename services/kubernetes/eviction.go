package kubernetes

import (
	"fmt"
	"math"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// subresourceEviction is the pods subresource a real apiserver serves at
// POST .../pods/{name}/eviction (policy/v1 Eviction). It has no group of its
// own: it hangs off the core Pod resource, same as /log and /exec would.
const subresourceEviction = "eviction"

// evictPod handles POST .../namespaces/{ns}/pods/{name}/eviction: it deletes
// the named Pod unless doing so would violate a PodDisruptionBudget whose
// selector matches it, in which case it responds 429 Too Many Requests and
// leaves the Pod in place, mirroring the real apiserver's eviction handler.
func (s *ClusterState) evictPod(w http.ResponseWriter, r *http.Request, namespace, name string) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, "k8s api: pods/eviction: method not allowed: "+r.Method)

		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	key := podKey(namespace, name)

	pod, ok := s.pods[key]
	if !ok {
		writeNotFound(w, "k8s api: pod not found: "+key)

		return
	}

	if !checkPreconditions(w, r, "Pod", pod) {
		return
	}

	// A Pod that no longer counts towards any budget is simply deleted.
	if !canIgnorePDB(pod) {
		if status := s.checkPDBAllowsEvictionLocked(namespace, pod, isDryRun(r)); status != nil {
			writeJSON(w, int(status.Code), status)

			return
		}
	}

	if !isDryRun(r) {
		pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
			Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, LastTransitionTime: s.now(),
			Reason: "EvictionByEvictionAPI", Message: "Eviction API: evicting",
		})
		s.deletePodRequestLocked(r, pod)
	}

	writeJSON(w, http.StatusCreated, &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1},
		Status:   metav1.StatusSuccess,
		Code:     http.StatusCreated,
	})
}

func canIgnorePDB(pod *corev1.Pod) bool {
	return podTerminal(pod) || pod.Status.Phase == corev1.PodPending || pod.DeletionTimestamp != nil
}

// checkPDBAllowsEvictionLocked returns a non-nil Status when the eviction is
// refused: 429 when the matching PodDisruptionBudget has no disruption left,
// 500 when more than one matches. Callers hold s.mu.
func (s *ClusterState) checkPDBAllowsEvictionLocked(namespace string, pod *corev1.Pod, dryRun bool) *metav1.Status {
	matching := s.matchingPDBsLocked(namespace, pod)

	switch {
	case len(matching) == 0:
		return nil
	case len(matching) > 1:
		return &metav1.Status{
			TypeMeta: metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1},
			Status:   metav1.StatusFailure,
			Code:     http.StatusInternalServerError,
			Message:  "This pod has more than one PodDisruptionBudget, which the eviction subresource does not support.",
		}
	}

	pdb := matching[0]
	// The selector parsed in matchingPDBsLocked.
	sel, _ := metav1.LabelSelectorAsSelector(pdb.Spec.Selector)
	expected, healthy := s.matchingPodCountsLocked(namespace, sel)
	desiredHealthy, allowed := disruptionBudget(pdb, expected, healthy)

	if !dryRun {
		updatePDBStatusLocked(pdb, healthy, desiredHealthy, allowed, expected)
	}

	if !podReady(pod) && unhealthyEvictable(pdb, healthy, desiredHealthy) {
		return nil
	}

	if allowed <= 0 {
		return pdbBlockedStatus(pdb.Name, desiredHealthy, healthy)
	}

	return nil
}

// unhealthyEvictable reports whether a Pod that is not Ready may be evicted
// without spending the budget.
func unhealthyEvictable(pdb *policyv1.PodDisruptionBudget, healthy, desiredHealthy int) bool {
	if p := pdb.Spec.UnhealthyPodEvictionPolicy; p != nil && *p == policyv1.AlwaysAllow {
		return true
	}

	return desiredHealthy > 0 && healthy >= desiredHealthy
}

func (s *ClusterState) matchingPDBsLocked(namespace string, pod *corev1.Pod) []*policyv1.PodDisruptionBudget {
	var out []*policyv1.PodDisruptionBudget

	for _, pdb := range s.pdbs {
		if pdb.Namespace != namespace || pdb.Spec.Selector == nil {
			continue
		}

		sel, err := metav1.LabelSelectorAsSelector(pdb.Spec.Selector)
		if err == nil && sel.Matches(labels.Set(pod.Labels)) {
			out = append(out, pdb)
		}
	}

	return out
}

// matchingPodCountsLocked returns, among namespace's non-terminal Pods
// matching sel: expected (the total count) and healthy (those Running and
// Ready), the inputs a PodDisruptionBudget's status is computed from.
// Callers hold s.mu.
func (s *ClusterState) matchingPodCountsLocked(namespace string, sel labels.Selector) (expected, healthy int) {
	for _, p := range s.pods {
		if p.Namespace != namespace || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}

		if !sel.Matches(labels.Set(p.Labels)) {
			continue
		}

		expected++

		if p.DeletionTimestamp == nil && p.Status.Phase == corev1.PodRunning && podReady(p) {
			healthy++
		}
	}

	return expected, healthy
}

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}

	return false
}

// disruptionBudget resolves a PDB's minAvailable/maxUnavailable (int or
// percent of expected) into the desired healthy count and how many further
// disruptions are currently allowed against it.
func disruptionBudget(pdb *policyv1.PodDisruptionBudget, expected, healthy int) (desiredHealthy, allowed int) {
	switch {
	case pdb.Spec.MinAvailable != nil:
		v, err := intstr.GetScaledValueFromIntOrPercent(pdb.Spec.MinAvailable, expected, true)
		if err != nil {
			v = expected
		}

		desiredHealthy = v
	case pdb.Spec.MaxUnavailable != nil:
		v, err := intstr.GetScaledValueFromIntOrPercent(pdb.Spec.MaxUnavailable, expected, false)
		if err != nil {
			v = 0
		}

		desiredHealthy = expected - v
	default:
		desiredHealthy = 0
	}

	return desiredHealthy, healthy - desiredHealthy
}

// updatePDBStatusLocked mirrors the observed counts onto the PDB's status, the
// same fields the (absent) disruption controller would keep in sync. Callers
// hold s.mu.
func updatePDBStatusLocked(pdb *policyv1.PodDisruptionBudget, healthy, desiredHealthy, allowed, expected int) {
	pdb.Status.CurrentHealthy = int32(healthy)        //nolint:gosec // pod counts are far below int32 range
	pdb.Status.DesiredHealthy = int32(desiredHealthy) //nolint:gosec // pod counts are far below int32 range
	pdb.Status.ExpectedPods = int32(expected)         //nolint:gosec // pod counts are far below int32 range
	pdb.Status.DisruptionsAllowed = clampToInt32(allowed)
	pdb.Status.ObservedGeneration = pdb.Generation
}

// clampToInt32 narrows a disruption count to int32, clamping to [0,
// math.MaxInt32]. allowed can go negative when a PDB is already violated
// (more disruptions have happened than the budget permits), which the 429
// decision in checkPDBAllowsEvictionLocked relies on seeing as "no budget
// left" rather than a negative DisruptionsAllowed on the wire, matching
// what a real PodDisruptionBudgetStatus reports. The upper clamp makes the
// int->int32 narrowing a deliberate, bound-checked conversion instead of
// gosec G115's unchecked one (mirrors safeInt32 in server/aws/eks/operations.go).
func clampToInt32(v int) int32 {
	switch {
	case v < 0:
		return 0
	case v > math.MaxInt32:
		return math.MaxInt32
	default:
		return int32(v)
	}
}

// pdbBlockedStatus builds the 429 Status a real apiserver returns when an
// eviction would violate a PodDisruptionBudget.
func pdbBlockedStatus(pdbName string, desiredHealthy, healthy int) *metav1.Status {
	status := apierrors.NewTooManyRequests("Cannot evict pod as it would violate the pod's disruption budget.", 0).ErrStatus
	status.TypeMeta = metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1}

	if status.Details == nil {
		status.Details = &metav1.StatusDetails{}
	}

	status.Details.Causes = append(status.Details.Causes, metav1.StatusCause{
		Type: policyv1.DisruptionBudgetCause,
		Message: fmt.Sprintf("The disruption budget %s needs %d healthy pods and has %d currently",
			pdbName, desiredHealthy, healthy),
	})

	return &status
}
