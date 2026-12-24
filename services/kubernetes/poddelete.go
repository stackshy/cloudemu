package kubernetes

import (
	"net/http"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Graceful Pod deletion. A delete or eviction that states a positive
// gracePeriodSeconds leaves the Pod Terminating until the grace ends. One that
// states none removes it at once (or staged, with lifecycle progression): the
// emulated containers exit as soon as they are told to, so the Pod's own
// terminationGracePeriodSeconds is never waited out. A grace period ends on the
// next request or APIServer.TickAll, which serve runs on a ticker and a
// library caller runs itself (a watch alone does not advance it).

// deletePodRequestLocked applies an API delete or eviction of pod with the
// request's DeleteOptions. Callers hold s.mu.
func (s *ClusterState) deletePodRequestLocked(r *http.Request, pod *corev1.Pod) {
	s.applyPropagationLocked(r, "", kindPod, pod)

	// The controller replaces a Pod as soon as it is gone or terminating.
	defer s.syncPodOwnerLocked(pod)

	requested := deleteOptionsFrom(r).GracePeriodSeconds
	if requested == nil {
		if !pendingDeletion(pod) {
			s.deletePodLocked(pod)
		}

		return
	}

	period := *requested

	switch {
	case pod.Spec.NodeName == "" || podTerminal(pod):
		period = 0
	case period < 0:
		period = 1
	}

	if period == 0 {
		s.forceDeletePodLocked(pod)

		return
	}

	s.terminatePodLocked(pod, period)
}

// pendingDeletion reports whether a delete stating no grace period leaves pod
// as it is: a grace period is running, or finalizers already hold it.
func pendingDeletion(pod *corev1.Pod) bool {
	grace := pod.DeletionGracePeriodSeconds

	return grace != nil && (*grace > 0 || pod.DeletionTimestamp != nil && len(pod.Finalizers) > 0)
}

// syncPodOwnerLocked runs the controller of a Pod that was deleted, started
// terminating or became schedulable, so it replaces the Pod and refreshes its
// status. A Job is left alone: its finished Pods are not run again. In library
// mode nothing else drives this. Callers hold s.mu.
func (s *ClusterState) syncPodOwnerLocked(pod *corev1.Pod) {
	ref := metav1.GetControllerOf(pod)
	if ref == nil || ref.Kind == kindJob {
		return
	}

	st, obj := s.controllerObjectLocked(pod.Namespace, ref)
	if obj == nil {
		return
	}

	if parent := metav1.GetControllerOf(obj); parent != nil && parent.Kind == hpaTargetKindDeployment {
		if dep, ok := s.deployments[deploymentKey(pod.Namespace, parent.Name)]; ok && dep.UID == parent.UID {
			s.reconcileDeploymentLocked(dep)
			dep.ResourceVersion = s.nextClusterRVLocked()
			s.wDeployments.publish(EventModified, dep.Namespace, *dep.DeepCopy())
		}

		return
	}

	if st.def.reconcile == nil || obj.GetDeletionTimestamp() != nil {
		return
	}

	st.def.reconcile(s, obj)
	s.stampRegistryRVLocked(obj)
	st.watch.publish(EventModified, obj.GetNamespace(), *obj.DeepCopy())
}

// forceDeletePodLocked deletes with no grace: a timestamp already set makes
// deletePodLocked skip the staged teardown. Callers hold s.mu.
func (s *ClusterState) forceDeletePodLocked(pod *corev1.Pod) {
	if pod.DeletionTimestamp == nil {
		now := s.now()
		pod.DeletionTimestamp = &now
	}

	pod.DeletionGracePeriodSeconds = new(int64)
	s.deletePodLocked(pod)
}

// terminatePodLocked starts a grace period, or shortens a running one; it
// never lengthens it. Callers hold s.mu.
func (s *ClusterState) terminatePodLocked(pod *corev1.Pod, period int64) {
	var due time.Time

	switch current := pod.DeletionGracePeriodSeconds; {
	case pod.DeletionTimestamp == nil:
		due = s.now().Add(time.Duration(period) * time.Second)
	case current != nil && period < *current:
		due = pod.DeletionTimestamp.Add(time.Duration(period-*current) * time.Second)
	default:
		return
	}

	s.graceMayPend.Store(true)

	at := metav1.NewTime(due)
	pod.DeletionTimestamp = &at
	pod.DeletionGracePeriodSeconds = &period
	pod.ResourceVersion = s.nextClusterRVLocked()

	s.wPods.publish(EventModified, pod.Namespace, *pod.DeepCopy())
	s.resyncEndpointsForNamespaceLocked(pod.Namespace)
}

func graceExpired(pod *corev1.Pod, now time.Time) bool {
	grace := pod.DeletionGracePeriodSeconds

	return grace != nil && *grace > 0 && pod.DeletionTimestamp != nil && !now.Before(pod.DeletionTimestamp.Time)
}

// reapExpiredPods removes the Pods whose grace period has ended; one still
// holding finalizers stays Terminating with no grace left.
func (s *ClusterState) reapExpiredPods() bool {
	if !s.graceMayPend.Load() {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().Time
	reaped, waiting := false, false

	for _, key := range s.sortedPodKeysLocked() {
		pod, ok := s.pods[key]
		if !ok {
			continue
		}

		if graceExpired(pod, now) {
			pod.DeletionGracePeriodSeconds = new(int64)
			s.deletePodLocked(pod)
			s.syncPodOwnerLocked(pod)

			reaped = true

			continue
		}

		waiting = waiting || pod.DeletionGracePeriodSeconds != nil && *pod.DeletionGracePeriodSeconds > 0
	}

	s.graceMayPend.Store(waiting)

	return reaped
}

// settle completes the deletions that waited on time or on dependents, and
// those of objects left without an owner. It
// reports whether anything changed.
func (s *ClusterState) settle() bool {
	reaped := s.reapExpiredPods()
	finished := s.finishForeground()
	collected := s.collectPendingGarbage()

	return reaped || finished || collected
}
