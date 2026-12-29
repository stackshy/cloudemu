package kubernetes

import (
	"sort"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Annotations the upstream deployment controller keeps on a Deployment and its
// ReplicaSets. `kubectl rollout history` and `kubectl rollout undo` read them.
const (
	annRevision         = "deployment.kubernetes.io/revision"
	annRevisionHistory  = "deployment.kubernetes.io/revision-history"
	annDesiredReplicas  = "deployment.kubernetes.io/desired-replicas"
	annChangeCause      = "kubernetes.io/change-cause"
	defaultRevisionKeep = 10
)

// rsLabels returns a ReplicaSet's labels: the pod template's labels plus
// pod-template-hash, so a list by the Deployment's selector finds it (kubectl's
// rollout commands list ReplicaSets that way).
func rsLabels(dep *appsv1.Deployment) map[string]any {
	labels := make(map[string]any, len(dep.Spec.Template.Labels))
	for k, v := range dep.Spec.Template.Labels {
		labels[k] = v
	}

	labels[podTemplateHashLabel] = podTemplateHash(dep.Spec.Template)

	return labels
}

// revisionOf returns the deployment.kubernetes.io/revision of rs, 0 when unset.
func revisionOf(rs *unstructured.Unstructured) int64 {
	rev, err := strconv.ParseInt(rs.GetAnnotations()[annRevision], 10, 64)
	if err != nil {
		return 0
	}

	return rev
}

// setRSDesiredReplicas records the Deployment's replica target on rs.
func setRSDesiredReplicas(rs *unstructured.Unstructured, desired int) {
	ann := rs.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}

	ann[annDesiredReplicas] = strconv.Itoa(desired)
	rs.SetAnnotations(ann)
}

// setDeploymentRevision gives the current ReplicaSet the next revision when it
// is new or was an older revision brought back by a rollback (the old number
// goes into revision-history, as upstream does), copies the change-cause, and
// mirrors the revision onto the Deployment.
func setDeploymentRevision(dep *appsv1.Deployment, current *unstructured.Unstructured, owned []*unstructured.Unstructured) {
	var maxOther int64

	for _, rs := range owned {
		if rs.GetName() == current.GetName() {
			continue
		}

		if rev := revisionOf(rs); rev > maxOther {
			maxOther = rev
		}
	}

	ann := current.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}

	if cur := revisionOf(current); cur == 0 || cur <= maxOther {
		if cur > 0 {
			ann[annRevisionHistory] = appendRevisionHistory(ann[annRevisionHistory], cur)
		}

		ann[annRevision] = strconv.FormatInt(maxOther+1, 10)
	}

	if cause, ok := dep.Annotations[annChangeCause]; ok {
		ann[annChangeCause] = cause
	}

	current.SetAnnotations(ann)

	if dep.Annotations == nil {
		dep.Annotations = map[string]string{}
	}

	dep.Annotations[annRevision] = ann[annRevision]
}

func appendRevisionHistory(history string, rev int64) string {
	r := strconv.FormatInt(rev, 10)
	if history == "" {
		return r
	}

	return history + "," + r
}

// revisionHistoryLimit is spec.revisionHistoryLimit, defaulting to 10.
func revisionHistoryLimit(dep *appsv1.Deployment) int {
	if dep.Spec.RevisionHistoryLimit == nil || *dep.Spec.RevisionHistoryLimit < 0 {
		return defaultRevisionKeep
	}

	return int(*dep.Spec.RevisionHistoryLimit)
}

// sortByRevision orders ReplicaSets oldest revision first.
func sortByRevision(items []*unstructured.Unstructured) {
	sort.SliceStable(items, func(i, j int) bool {
		return revisionOf(items[i]) < revisionOf(items[j])
	})
}

const defaultProgressDeadlineSeconds = 600

// deploymentCondition builds a True condition of the given type, keeping the
// previous lastTransitionTime when the status didn't change and the previous
// lastUpdateTime when nothing about the condition changed.
func deploymentCondition(
	prev []appsv1.DeploymentCondition, typ appsv1.DeploymentConditionType, reason, message string, now metav1.Time,
) appsv1.DeploymentCondition {
	cond := appsv1.DeploymentCondition{
		Type: typ, Status: corev1.ConditionTrue, Reason: reason, Message: message,
		LastUpdateTime: now, LastTransitionTime: now,
	}

	for i := range prev {
		if prev[i].Type != typ || prev[i].Status != cond.Status || prev[i].LastTransitionTime.IsZero() {
			continue
		}

		cond.LastTransitionTime = prev[i].LastTransitionTime

		if prev[i].Reason == reason && prev[i].Message == message && !prev[i].LastUpdateTime.IsZero() {
			cond.LastUpdateTime = prev[i].LastUpdateTime
		}
	}

	return cond
}
