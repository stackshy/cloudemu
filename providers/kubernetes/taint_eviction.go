package kubernetes

// taint_eviction.go models the kube-controller-manager taint-eviction
// controller and the DefaultTolerationSeconds admission plugin.
//
// When a node carries a NoExecute taint, every Pod bound to it that does not
// tolerate it is deleted at once; a Pod that tolerates it with tolerationSeconds
// is deleted that many seconds after the controller first saw the taint on its
// node (taking the minimum across the tolerations used); a Pod tolerating it
// without tolerationSeconds stays. Removing the taint cancels a pending
// eviction. Expiry is evaluated on the cluster clock by TickTaintEviction, and
// immediately whenever a Node is written or a Pod is created.

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const (
	taintNodeNotReady    = "node.kubernetes.io/not-ready"
	taintNodeUnreachable = "node.kubernetes.io/unreachable"

	// defaultTolerationSeconds is what the DefaultTolerationSeconds admission
	// plugin grants for the not-ready and unreachable taints.
	defaultTolerationSeconds int64 = 300

	reasonDeletionByTaintManager = "DeletionByTaintManager"
	reasonTaintManagerEviction   = "TaintManagerEviction"
)

// daemonSetNoScheduleTaintKeys are the NoSchedule taints the DaemonSet
// controller adds tolerations for on every DaemonSet Pod.
func daemonSetNoScheduleTaintKeys() []string {
	return []string{
		"node.kubernetes.io/disk-pressure",
		"node.kubernetes.io/memory-pressure",
		"node.kubernetes.io/pid-pressure",
		"node.kubernetes.io/unschedulable",
	}
}

// noExecuteTaints returns the NoExecute taints of a node.
func noExecuteTaints(taints []corev1.Taint) []corev1.Taint {
	var out []corev1.Taint

	for i := range taints {
		if taints[i].Effect == corev1.TaintEffectNoExecute {
			out = append(out, taints[i])
		}
	}

	return out
}

// evictionDecision reports, for a Pod's tolerations against a node's NoExecute
// taints, whether it is evicted immediately, and otherwise the toleration
// window (nil: tolerated forever). It mirrors the upstream controller: an
// untolerated taint evicts now; among the tolerations used, tolerationSeconds
// <= 0 evicts now and the smallest positive value wins.
func evictionDecision(tols []corev1.Toleration, taints []corev1.Taint) (immediate bool, window *time.Duration) {
	var minSeconds *int64

	for i := range taints {
		matched := false

		for j := range tols {
			if !tolerationMatchesTaint(&tols[j], &taints[i]) {
				continue
			}

			matched = true
			ts := tols[j].TolerationSeconds

			if ts == nil {
				continue
			}

			if *ts <= 0 {
				return true, nil
			}

			if minSeconds == nil || *ts < *minSeconds {
				v := *ts
				minSeconds = &v
			}
		}

		if !matched {
			return true, nil
		}
	}

	if minSeconds == nil {
		return false, nil
	}

	d := time.Duration(*minSeconds) * time.Second

	return false, &d
}

// stampNoExecuteTimeAdded sets spec.taints[].timeAdded on NoExecute taints that
// lack it (kubectl sends none), mutating obj in place so the stored and
// published object carry it. An existing timeAdded is left untouched.
func stampNoExecuteTimeAdded(obj *unstructured.Unstructured, now metav1.Time) {
	raw, found, _ := unstructured.NestedSlice(obj.Object, "spec", "taints")
	if !found {
		return
	}

	stamp := now.UTC().Format(time.RFC3339)
	changed := false

	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		if effect, _ := m["effect"].(string); effect != string(corev1.TaintEffectNoExecute) {
			continue
		}

		if v, _ := m["timeAdded"].(string); v == "" {
			m["timeAdded"] = stamp
			changed = true
		}
	}

	if changed {
		_ = unstructured.SetNestedSlice(obj.Object, raw, "spec", "taints")
	}
}

// noExecuteByNodeLocked maps node name to its NoExecute taints (only nodes that
// have any). Callers hold s.mu (read or write).
func (s *ClusterState) noExecuteByNodeLocked() map[string][]corev1.Taint {
	store := s.reg.getStore("", "v1", "nodes")
	if store == nil {
		return nil
	}

	var out map[string][]corev1.Taint

	for _, obj := range store.items {
		ne := noExecuteTaints(nodeTaintsOf(obj))
		if len(ne) == 0 {
			continue
		}

		if out == nil {
			out = map[string][]corev1.Taint{}
		}

		out[obj.GetName()] = ne
	}

	return out
}

// TickTaintEviction evicts Pods whose NoExecute toleration window has elapsed on
// the cluster clock. It reports whether any Pod was evicted. The common case (no
// NoExecute taint anywhere, no pending timer) returns under the read lock.
func (s *ClusterState) TickTaintEviction() bool {
	s.mu.RLock()
	idle := len(s.taintEvictions) == 0 && len(s.noExecuteByNodeLocked()) == 0
	s.mu.RUnlock()

	if idle {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.processNoExecuteLocked()
}

// processNoExecuteLocked runs one pass of the taint-eviction controller over
// every bound Pod in name-sorted order, returning true when it evicted any.
// Callers hold s.mu.
func (s *ClusterState) processNoExecuteLocked() bool {
	byNode := s.noExecuteByNodeLocked()
	if len(byNode) == 0 {
		if len(s.taintEvictions) > 0 {
			s.taintEvictions = map[types.UID]time.Time{}
		}

		return false
	}

	now := s.now().Time
	live := map[types.UID]bool{}
	evicted := false

	for _, key := range s.sortedPodKeysLocked() {
		pod := s.pods[key]
		if !taintCandidate(pod) {
			continue
		}

		taints := byNode[pod.Spec.NodeName]
		if len(taints) == 0 {
			continue
		}

		gone, pending := s.processPodTaintsLocked(pod, taints, now)
		evicted = evicted || gone
		live[pod.UID] = pending
	}

	for uid := range s.taintEvictions {
		if !live[uid] {
			delete(s.taintEvictions, uid)
		}
	}

	return evicted
}

// taintCandidate reports whether the taint manager may judge pod. A nil pod is
// one an earlier eviction's owner reconcile already removed; a Pod that is
// terminating or finished is left alone.
func taintCandidate(pod *corev1.Pod) bool {
	return pod != nil && pod.DeletionTimestamp == nil && !podTerminal(pod)
}

// processPodTaintsLocked applies the eviction decision to one Pod: it reports
// whether the Pod was evicted now, and whether a toleration timer is still
// pending for it. Callers hold s.mu.
func (s *ClusterState) processPodTaintsLocked(
	pod *corev1.Pod, taints []corev1.Taint, now time.Time,
) (evicted, pending bool) {
	immediate, window := evictionDecision(pod.Spec.Tolerations, taints)

	if immediate {
		s.evictForTaintLocked(pod)

		return true, false
	}

	if window == nil {
		return false, false
	}

	if due := s.taintEvictionDueLocked(pod, now.Add(*window)); !now.Before(due) {
		s.evictForTaintLocked(pod)

		return true, false
	}

	return false, true
}

// taintEvictionDueLocked records (or keeps the earlier of) a Pod's eviction
// deadline and returns it. Callers hold s.mu.
func (s *ClusterState) taintEvictionDueLocked(pod *corev1.Pod, candidate time.Time) time.Time {
	if cur, ok := s.taintEvictions[pod.UID]; ok && cur.Before(candidate) {
		return cur
	}

	s.taintEvictions[pod.UID] = candidate

	return candidate
}

// evictForTaintLocked marks the Pod as disrupted by the taint manager, records
// the TaintManagerEviction event and deletes it through the same path as an API
// delete (so finalizers and staged Terminating are honored). Callers hold s.mu.
func (s *ClusterState) evictForTaintLocked(pod *corev1.Pod) {
	delete(s.taintEvictions, pod.UID)

	now := s.now()
	cond := corev1.PodCondition{
		Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, LastTransitionTime: now,
		Reason: reasonDeletionByTaintManager, Message: "Taint manager: deleting due to NoExecute taint",
	}

	replaced := false

	for i := range pod.Status.Conditions {
		if pod.Status.Conditions[i].Type == cond.Type {
			pod.Status.Conditions[i] = cond
			replaced = true
		}
	}

	if !replaced {
		pod.Status.Conditions = append(pod.Status.Conditions, cond)
	}

	s.recordEventLocked(objectReferenceForPod(pod), reasonTaintManagerEviction,
		"Marking for deletion Pod "+pod.Namespace+"/"+pod.Name)
	s.deletePodLocked(pod)
	s.syncPodOwnerLocked(pod)
}

// addDefaultTolerationSeconds is the DefaultTolerationSeconds admission plugin:
// for each of the not-ready and unreachable taints, add a 300s NoExecute
// toleration unless the Pod already tolerates that key with NoExecute (or an
// empty effect).
func addDefaultTolerationSeconds(spec *corev1.PodSpec) {
	for _, key := range []string{taintNodeNotReady, taintNodeUnreachable} {
		if tolerates(spec.Tolerations, key, corev1.TaintEffectNoExecute) {
			continue
		}

		secs := defaultTolerationSeconds
		spec.Tolerations = append(spec.Tolerations, corev1.Toleration{
			Key: key, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoExecute, TolerationSeconds: &secs,
		})
	}
}

// addDaemonSetTolerations adds the tolerations the DaemonSet controller stamps on
// every DaemonSet Pod (not-ready/unreachable NoExecute without a time limit, and
// the NoSchedule pressure/unschedulable taints), skipping ones already tolerated.
func addDaemonSetTolerations(spec *corev1.PodSpec) {
	add := func(key string, effect corev1.TaintEffect) {
		if tolerates(spec.Tolerations, key, effect) {
			return
		}

		spec.Tolerations = append(spec.Tolerations, corev1.Toleration{
			Key: key, Operator: corev1.TolerationOpExists, Effect: effect,
		})
	}

	add(taintNodeNotReady, corev1.TaintEffectNoExecute)
	add(taintNodeUnreachable, corev1.TaintEffectNoExecute)

	for _, key := range daemonSetNoScheduleTaintKeys() {
		add(key, corev1.TaintEffectNoSchedule)
	}
}

// tolerates reports whether any toleration already covers key with effect.
func tolerates(tols []corev1.Toleration, key string, effect corev1.TaintEffect) bool {
	probe := corev1.Taint{Key: key, Effect: effect}

	return taintTolerated(&probe, tols)
}
