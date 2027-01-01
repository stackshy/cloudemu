package kubernetes

import (
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// quotaScope is one condition a quota sets on the Pods it counts.
type quotaScope = corev1.ScopedResourceSelectorRequirement

// quotaScopes returns every scope of a quota, from spec.scopes and from
// spec.scopeSelector. As upstream, a name in spec.scopes means Exists.
func quotaScopes(quota *unstructured.Unstructured) []quotaScope {
	names, _, _ := unstructured.NestedStringSlice(quota.Object, "spec", "scopes")
	scopes := make([]quotaScope, 0, len(names))

	for _, name := range names {
		scopes = append(scopes, quotaScope{
			ScopeName: corev1.ResourceQuotaScope(name), Operator: corev1.ScopeSelectorOpExists,
		})
	}

	raw, found, err := unstructured.NestedMap(quota.Object, "spec", "scopeSelector")
	if err != nil || !found {
		return scopes
	}

	var selector corev1.ScopeSelector
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &selector); err != nil {
		return scopes
	}

	return append(scopes, selector.MatchExpressions...)
}

// quotasSelecting returns the matches whose scopes select pod, a Pod being
// created. Its phase is not looked at: the client sends it, so it must not let
// the Pod past a quota. A nil pod stands for an object of another kind, which
// scopes do not select, so all matches stay.
func quotasSelecting(pod *corev1.Pod, matches []quotaMatch) []quotaMatch {
	if pod == nil {
		return matches
	}

	return slices.DeleteFunc(matches, func(m quotaMatch) bool {
		return !podInScopes(pod, m.scopes)
	})
}

// quotaCountsPod reports whether a quota with these scopes counts a stored pod
// under the hard key. As upstream, "pods" leaves out finished Pods, while
// "count/pods" has every stored one.
func quotaCountsPod(pod *corev1.Pod, key string, scopes []quotaScope) bool {
	if !strings.HasPrefix(key, quotaCountPrefix) && podTerminal(pod) {
		return false
	}

	return podInScopes(pod, scopes)
}

// podInScopes reports whether pod matches every one of scopes.
func podInScopes(pod *corev1.Pod, scopes []quotaScope) bool {
	for i := range scopes {
		if !podInScope(pod, &scopes[i]) {
			return false
		}
	}

	return true
}

// podInScope reports whether pod matches one scope. No Pod matches a scope that
// is not supported.
func podInScope(pod *corev1.Pod, scope *quotaScope) bool {
	deadline := pod.Spec.ActiveDeadlineSeconds

	switch scope.ScopeName {
	case corev1.ResourceQuotaScopeBestEffort:
		return podBestEffort(pod)
	case corev1.ResourceQuotaScopeNotBestEffort:
		return !podBestEffort(pod)
	case corev1.ResourceQuotaScopeTerminating:
		return deadline != nil && *deadline >= 0
	case corev1.ResourceQuotaScopeNotTerminating:
		return deadline == nil
	case corev1.ResourceQuotaScopePriorityClass:
		return priorityClassSelected(pod.Spec.PriorityClassName, scope)
	case corev1.ResourceQuotaScopeCrossNamespacePodAffinity:
		return crossNamespaceSelected(pod, scope)
	default:
		return false
	}
}

// crossNamespaceSelected matches a Pod that sets namespaces or
// namespaceSelector on a pod affinity or anti-affinity term. Exists is the
// operator this scope uses.
func crossNamespaceSelected(pod *corev1.Pod, scope *quotaScope) bool {
	crosses := podCrossNamespaceAffinity(pod)

	switch scope.Operator {
	case "", corev1.ScopeSelectorOpExists:
		return crosses
	case corev1.ScopeSelectorOpDoesNotExist:
		return !crosses
	case corev1.ScopeSelectorOpIn, corev1.ScopeSelectorOpNotIn:
		// This scope takes no values, so these operators match no Pod.
		return false
	default:
		return false
	}
}

func podCrossNamespaceAffinity(pod *corev1.Pod) bool {
	if pod.Spec.Affinity == nil {
		return false
	}

	affinity := pod.Spec.Affinity
	if affinity.PodAffinity != nil && termsCrossNamespace(
		affinity.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution,
		affinity.PodAffinity.PreferredDuringSchedulingIgnoredDuringExecution) {
		return true
	}

	if affinity.PodAntiAffinity != nil && termsCrossNamespace(
		affinity.PodAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution,
		affinity.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution) {
		return true
	}

	return false
}

func termsCrossNamespace(required []corev1.PodAffinityTerm, preferred []corev1.WeightedPodAffinityTerm) bool {
	for i := range required {
		if termCrossesNamespace(&required[i]) {
			return true
		}
	}

	for i := range preferred {
		if termCrossesNamespace(&preferred[i].PodAffinityTerm) {
			return true
		}
	}

	return false
}

func termCrossesNamespace(term *corev1.PodAffinityTerm) bool {
	return len(term.Namespaces) > 0 || term.NamespaceSelector != nil
}

// priorityClassSelected applies a PriorityClass selector to the class of a Pod.
// As in a label selector, NotIn also selects a Pod with no class.
func priorityClassSelected(class string, scope *quotaScope) bool {
	switch scope.Operator {
	case corev1.ScopeSelectorOpIn:
		return class != "" && slices.Contains(scope.Values, class)
	case corev1.ScopeSelectorOpNotIn:
		return class == "" || !slices.Contains(scope.Values, class)
	case corev1.ScopeSelectorOpExists:
		return class != ""
	case corev1.ScopeSelectorOpDoesNotExist:
		return class == ""
	default:
		return false
	}
}

// podBestEffort reports whether the pod has no CPU or memory request or limit.
// Other resources, including ephemeral storage, leave a pod BestEffort.
func podBestEffort(pod *corev1.Pod) bool {
	if pod.Spec.Resources != nil &&
		(hasComputeQuantity(pod.Spec.Resources.Requests) || hasComputeQuantity(pod.Spec.Resources.Limits)) {
		return false
	}

	return !setComputeResources(pod.Spec.InitContainers) && !setComputeResources(pod.Spec.Containers)
}

func setComputeResources(containers []corev1.Container) bool {
	for i := range containers {
		res := &containers[i].Resources
		if hasComputeQuantity(res.Requests) || hasComputeQuantity(res.Limits) {
			return true
		}
	}

	return false
}

// hasComputeQuantity ignores a zero quantity, which upstream treats as not set.
func hasComputeQuantity(list corev1.ResourceList) bool {
	for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
		if q, ok := list[name]; ok && q.Sign() > 0 {
			return true
		}
	}

	return false
}
