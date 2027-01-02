package kubernetes

import (
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	resourcePVCs               = "persistentvolumeclaims"
	storageClassStorageSuffix  = ".storageclass.storage.k8s.io/requests.storage"
	storageClassPVCCountSuffix = ".storageclass.storage.k8s.io/persistentvolumeclaims"
)

// podComputeSpec maps a Pod compute ResourceQuota key (including the legacy
// bare "cpu" and "memory" request aliases) to its underlying resource name and
// whether it tracks limits rather than requests.
func podComputeSpec(key string) (resName corev1.ResourceName, isLimit, ok bool) {
	switch key {
	case "requests.cpu", string(corev1.ResourceCPU):
		return corev1.ResourceCPU, false, true
	case "requests.memory", string(corev1.ResourceMemory):
		return corev1.ResourceMemory, false, true
	case "limits.cpu":
		return corev1.ResourceCPU, true, true
	case "limits.memory":
		return corev1.ResourceMemory, true, true
	default:
		return "", false, false
	}
}

// pvcStorageClassForKey classifies a PVC storage or storage-class-scoped
// ResourceQuota key. An empty storageClass means the key matches all PVCs.
func pvcStorageClassForKey(key string) (storageClass string, isStorage, isCount bool) {
	if key == "requests.storage" {
		return "", true, false
	}

	if sc, ok := strings.CutSuffix(key, storageClassStorageSuffix); ok && sc != "" {
		return sc, true, false
	}

	if sc, ok := strings.CutSuffix(key, storageClassPVCCountSuffix); ok && sc != "" {
		return sc, false, true
	}

	return "", false, false
}

// podEffectiveCompute computes a Pod's effective request or limit for resName
// following Kubernetes ResourceQuota accounting: pod-level spec.resources wins
// when it sets the resource; otherwise app containers and sidecar init
// containers sum, regular init containers take the max, effective is
// max(appSum, initMax), and positive pod.Spec.Overhead is added. specified is
// false if any container omits the required resource (with requests falling
// back to limits).
func podEffectiveCompute(pod *corev1.Pod, resName corev1.ResourceName, isLimit bool) (qty resource.Quantity, specified bool) {
	if pod.Spec.Resources != nil {
		if q, ok := resourceReqValue(pod.Spec.Resources, resName, isLimit); ok {
			eff := q.DeepCopy()
			addPositiveOverhead(&eff, pod.Spec.Overhead, resName, isLimit)

			return eff, true
		}
	}

	if len(pod.Spec.Containers) == 0 {
		return resource.Quantity{}, false
	}

	appSum, appsOK := sumAppContainers(pod.Spec.Containers, resName, isLimit)
	sidecarSum, initMax, initOK := sumInitContainers(pod.Spec.InitContainers, resName, isLimit)
	appSum.Add(sidecarSum)

	eff := appSum
	if initMax.Cmp(eff) > 0 {
		eff = initMax
	}

	addPositiveOverhead(&eff, pod.Spec.Overhead, resName, isLimit)

	return eff, appsOK && initOK
}

func sumAppContainers(containers []corev1.Container, resName corev1.ResourceName, isLimit bool) (sum resource.Quantity, allOK bool) {
	allOK = true

	for i := range containers {
		q, ok := resourceReqValue(&containers[i].Resources, resName, isLimit)
		if !ok {
			allOK = false
			continue
		}

		if q.Sign() > 0 {
			sum.Add(q)
		}
	}

	return sum, allOK
}

func sumInitContainers(
	containers []corev1.Container, resName corev1.ResourceName, isLimit bool,
) (sidecarSum, initMax resource.Quantity, allOK bool) {
	allOK = true

	for i := range containers {
		ic := &containers[i]

		q, ok := resourceReqValue(&ic.Resources, resName, isLimit)
		if !ok {
			allOK = false
			continue
		}

		if q.Sign() <= 0 {
			continue
		}

		if isSidecarContainer(ic) {
			sidecarSum.Add(q)
			continue
		}

		// Sidecars declared earlier are already running while this init container executes.
		peak := q.DeepCopy()
		peak.Add(sidecarSum)

		if peak.Cmp(initMax) > 0 {
			initMax = peak
		}
	}

	return sidecarSum, initMax, allOK
}

// resourceReqValue looks up resName in reqs. Limits must be explicit; requests
// fall back to limits, matching Kubernetes defaulting for quota accounting.
func resourceReqValue(reqs *corev1.ResourceRequirements, resName corev1.ResourceName, isLimit bool) (resource.Quantity, bool) {
	if isLimit {
		q, ok := reqs.Limits[resName]
		return q, ok
	}

	if q, ok := reqs.Requests[resName]; ok {
		return q, true
	}

	q, ok := reqs.Limits[resName]

	return q, ok
}

func isSidecarContainer(c *corev1.Container) bool {
	return c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways
}

func addPositiveOverhead(dst *resource.Quantity, overhead corev1.ResourceList, resName corev1.ResourceName, isLimit bool) {
	if isLimit && dst.IsZero() {
		return
	}

	if q, ok := overhead[resName]; ok && q.Sign() > 0 {
		dst.Add(q)
	}
}

// sumPodComputeLocked sums the effective compute quantity of all non-terminal
// Pods in namespace matching scopes.
func sumPodComputeLocked(
	pods map[string]*corev1.Pod, namespace string, resName corev1.ResourceName, isLimit bool, scopes []quotaScope,
) resource.Quantity {
	total := resource.Quantity{}

	for _, p := range pods {
		if p.Namespace != namespace || podTerminal(p) || !podInScopes(p, scopes) {
			continue
		}

		q, _ := podEffectiveCompute(p, resName, isLimit)
		if q.Sign() > 0 {
			total.Add(q)
		}
	}

	return total
}

// pvcStorageRequest reads spec.resources.requests.storage from an unstructured
// PersistentVolumeClaim.
func pvcStorageRequest(obj *unstructured.Unstructured) (qty resource.Quantity, specified bool) {
	raw, found, err := unstructured.NestedString(obj.Object, "spec", "resources", "requests", "storage")
	if err != nil || !found || raw == "" {
		return resource.Quantity{}, false
	}

	q, err := resource.ParseQuantity(raw)
	if err != nil || q.Sign() < 0 {
		return resource.Quantity{}, false
	}

	return q, true
}

func pvcSpecStorageClass(obj *unstructured.Unstructured) (class string, set bool) {
	val, found, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", "storageClassName")
	if err != nil || !found || val == nil {
		return "", false
	}

	sc, ok := val.(string)

	return sc, ok
}

func pvcStorageClassName(obj *unstructured.Unstructured) string {
	if sc, found := obj.GetAnnotations()[corev1.BetaStorageClassAnnotation]; found {
		return sc
	}

	sc, _ := pvcSpecStorageClass(obj)

	return sc
}

func pvcStorageClassImmutableStatus(pvcName string) *metav1.Status {
	const statusUnprocessableEntity int32 = 422

	return &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1},
		Status:   metav1.StatusFailure,
		Code:     statusUnprocessableEntity,
		Reason:   metav1.StatusReasonInvalid,
		Message:  fmt.Sprintf("PersistentVolumeClaim %q is invalid: storage class is immutable", pvcName),
	}
}

// sumPVCStorageLocked sums spec.resources.requests.storage across all PVCs in
// namespace (filtered to storageClass when non-empty).
func sumPVCStorageLocked(store *registryStore, namespace, storageClass string) resource.Quantity {
	total := resource.Quantity{}
	if store == nil {
		return total
	}

	for _, obj := range store.items {
		if obj.GetNamespace() != namespace {
			continue
		}

		if storageClass != "" && pvcStorageClassName(obj) != storageClass {
			continue
		}

		q, ok := pvcStorageRequest(obj)
		if ok && q.Sign() > 0 {
			total.Add(q)
		}
	}

	return total
}

func countPVCStorageClassLocked(store *registryStore, namespace, storageClass string) int {
	if store == nil {
		return 0
	}

	count := 0

	for _, obj := range store.items {
		if obj.GetNamespace() == namespace && pvcStorageClassName(obj) == storageClass {
			count++
		}
	}

	return count
}

func objectNameOf(obj any) string {
	if m, ok := obj.(metav1.Object); ok {
		return m.GetName()
	}

	return ""
}

type quotaExceededItem struct {
	key       string
	requested resource.Quantity
	used      resource.Quantity
	limit     resource.Quantity
}

func quotaMissingResourcesStatus(resourcePlural, objName, quotaName string, missing []string) *metav1.Status {
	sort.Strings(missing)

	msg := fmt.Sprintf("%s %q is forbidden: failed quota: %s: must specify %s",
		resourcePlural, objName, quotaName, strings.Join(missing, ","))

	return &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1},
		Status:   metav1.StatusFailure,
		Code:     statusForbidden,
		Reason:   metav1.StatusReasonForbidden,
		Message:  msg,
	}
}

func quotaQuantityExceededStatus(
	resourcePlural, objName, quotaName, key string, requested, used, limit resource.Quantity,
) *metav1.Status {
	return quotaQuantitiesExceededStatus(resourcePlural, objName, quotaName, []quotaExceededItem{{
		key: key, requested: requested, used: used, limit: limit,
	}})
}

func quotaQuantitiesExceededStatus(resourcePlural, objName, quotaName string, items []quotaExceededItem) *metav1.Status {
	reqParts := make([]string, len(items))
	usedParts := make([]string, len(items))
	limParts := make([]string, len(items))

	for i := range items {
		it := &items[i]
		reqParts[i] = it.key + "=" + it.requested.String()
		usedParts[i] = it.key + "=" + it.used.String()
		limParts[i] = it.key + "=" + it.limit.String()
	}

	msg := fmt.Sprintf("%s %q is forbidden: exceeded quota: %s, requested: %s, used: %s, limited: %s",
		resourcePlural, objName, quotaName, strings.Join(reqParts, ","), strings.Join(usedParts, ","), strings.Join(limParts, ","))

	return &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1},
		Status:   metav1.StatusFailure,
		Code:     statusForbidden,
		Reason:   metav1.StatusReasonForbidden,
		Message:  msg,
	}
}
