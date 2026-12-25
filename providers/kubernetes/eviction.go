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

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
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
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: pods/eviction: method not allowed: "+r.Method)

		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	key := podKey(namespace, name)

	pod, ok := s.pods[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: pod not found: "+key)

		return
	}

	if !checkPreconditions(w, r, "Pod", pod) {
		return
	}

	// A Pod that no longer counts towards any budget is simply deleted.
	if !canIgnorePDB(pod) {
		if status := s.checkPDBAllowsEvictionLocked(namespace, pod, isDryRun(r)); status != nil {
			k8sstatus.WriteJSON(w, int(status.Code), status)

			return
		}
	}

	if !isDryRun(r) {
		s.setDisruptionTargetLocked(pod)
		s.deletePodRequestLocked(r, pod)
	}

	k8sstatus.WriteJSON(w, http.StatusCreated, &metav1.Status{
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

	var c disruptionCounts
	if dryRun {
		c = s.disruptionCountsLocked(pdb)
	} else {
		c = s.refreshPDBStatusLocked(pdb)
	}

	if !podReady(pod) && unhealthyEvictable(pdb, c.healthy, c.desired) {
		return nil
	}

	if c.allowed == 0 {
		return pdbBlockedStatus(pdb.Name, c.desired, c.healthy)
	}

	return nil
}

// setDisruptionTargetLocked records why pod is going away, once. Callers hold
// s.mu.
func (s *ClusterState) setDisruptionTargetLocked(pod *corev1.Pod) {
	condition := corev1.PodCondition{
		Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, LastTransitionTime: s.now(),
		Reason: "EvictionByEvictionAPI", Message: "Eviction API: evicting",
	}

	for i := range pod.Status.Conditions {
		current := &pod.Status.Conditions[i]
		if current.Type != condition.Type {
			continue
		}

		if current.Status != condition.Status || current.Reason != condition.Reason {
			*current = condition
			pod.ResourceVersion = s.nextClusterRVLocked()
		}

		return
	}

	pod.Status.Conditions = append(pod.Status.Conditions, condition)
	pod.ResourceVersion = s.nextClusterRVLocked()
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

func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}

	return false
}

// updatePDBStatusLocked mirrors the computed counts onto the PDB's status.
// Callers hold s.mu.
func updatePDBStatusLocked(pdb *policyv1.PodDisruptionBudget, c disruptionCounts) {
	pdb.Status.CurrentHealthy = clampToInt32(c.healthy)
	pdb.Status.DesiredHealthy = clampToInt32(c.desired)
	pdb.Status.ExpectedPods = clampToInt32(c.expected)
	pdb.Status.DisruptionsAllowed = clampToInt32(c.allowed)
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
