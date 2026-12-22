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
// terminationGracePeriodSeconds is never waited out.

// deletePodRequestLocked applies an API delete or eviction of pod with the
// request's DeleteOptions. Callers hold s.mu.
func (s *ClusterState) deletePodRequestLocked(r *http.Request, pod *corev1.Pod) {
	s.applyPropagationLocked(r, "", kindPod, pod)

	requested := deleteOptionsFrom(r).GracePeriodSeconds
	if requested == nil {
		if pod.DeletionGracePeriodSeconds == nil || *pod.DeletionGracePeriodSeconds == 0 {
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
	s.mu.RLock()
	now := s.now().Time
	due := false

	for _, pod := range s.pods {
		due = due || graceExpired(pod, now)
	}
	s.mu.RUnlock()

	if !due {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, key := range s.sortedPodKeysLocked() {
		if pod, ok := s.pods[key]; ok && graceExpired(pod, now) {
			pod.DeletionGracePeriodSeconds = new(int64)
			s.deletePodLocked(pod)
		}
	}

	return true
}

// settle completes the deletions that waited on time or on dependents. It
// reports whether anything changed.
func (s *ClusterState) settle() bool {
	reaped := s.reapExpiredPods()
	finished := s.finishForeground()

	return reaped || finished
}
