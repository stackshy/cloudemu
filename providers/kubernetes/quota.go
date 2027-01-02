package kubernetes

import (
	"slices"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// quotaCountPrefix is the "count/" hard-limit key prefix real ResourceQuota
// objects use for arbitrary (non-legacy) resource kinds, e.g.
// "count/deployments.apps" or "count/replicasets.apps".
const quotaCountPrefix = "count/"

// legacyQuotaResources are the core kinds real Kubernetes lets a quota's hard
// map reference by bare plural (no "count/" prefix, no group suffix): the
// pre-generic-quota resource set upstream never migrated onto the count/
// syntax for backward compatibility.
//
//nolint:gochecknoglobals // fixed protocol lookup set, not mutable state.
var legacyQuotaResources = map[string]bool{
	resourcePods: true, "configmaps": true, "secrets": true, "services": true,
	"replicationcontrollers": true, "resourcequotas": true, "persistentvolumeclaims": true,
	resourceEndpoints: true,
}

// checkAndReserveQuota enforces every namespace-scoped ResourceQuota's object
// count and compute/storage limits against the object being created. It returns
// a non-nil Status (403 Forbidden) when persisting the new object would omit a
// required resource or push any matching quota's used value past its hard
// limit; the caller must abandon the create and return the Status.
//
// On success (nil return), every ResourceQuota that tracks this resource has
// its status.used updated to reflect the object about to be persisted, so the
// reservation is atomic with the check under the caller's held s.mu.Lock;
// this method must only be called with that lock already held.
//
// A Pod does not use it, because a stored Pod may not count: its create calls
// checkQuotaLocked, and then releaseQuotaLocked once the Pod is stored.
func (s *ClusterState) checkAndReserveQuota(namespace, kind, resourcePlural string, obj any) *metav1.Status {
	store := s.reg.stores[regKey("", "v1", "resourcequotas")]
	if store == nil {
		return nil
	}

	group := s.quotaGroupLocked(kind, resourcePlural)
	matches := s.matchingQuotasForObjectLocked(store, namespace, kind, resourcePlural, group, obj)

	if status := quotaEnforce(resourcePlural, objectNameOf(obj), matches); status != nil {
		return status
	}

	perQuota := make(map[*unstructured.Unstructured]map[string]string)

	for i := range matches {
		m := &matches[i]
		next := m.used.DeepCopy()
		next.Add(m.requested)

		if perQuota[m.obj] == nil {
			perQuota[m.obj] = make(map[string]string)
		}

		perQuota[m.obj][m.key] = next.String()
	}

	for q, updates := range perQuota {
		s.syncQuotaUsedLocked(store, q, updates)
	}

	return nil
}

// checkQuotaLocked is the reservation-free variant used for Pods and on the
// dry-run path: it returns the same 403 a real create would, WITHOUT mutating
// any quota's status.used. A --dry-run=server create against an at-limit
// namespace must report the 403 a real apply would, not a false success.
// Callers hold s.mu.
//
// obj is the Pod or unstructured object being created (or nil). For Pods, a
// quota whose scopes do not select the Pod does not refuse it.
func (s *ClusterState) checkQuotaLocked(namespace, kind, resourcePlural string, obj any) *metav1.Status {
	store := s.reg.stores[regKey("", "v1", "resourcequotas")]
	if store == nil {
		return nil
	}

	group := s.quotaGroupLocked(kind, resourcePlural)
	matches := s.matchingQuotasForObjectLocked(store, namespace, kind, resourcePlural, group, obj)

	if kind == kindPod {
		pod, _ := obj.(*corev1.Pod)
		matches = quotasSelecting(pod, matches)
	}

	return quotaEnforce(resourcePlural, objectNameOf(obj), matches)
}

func pvcBetaAnnotationImmutable(cur, next *unstructured.Unstructured, curSpecSet, nextSpecSet bool, nextSpec string) bool {
	curBeta := cur.GetAnnotations()[corev1.BetaStorageClassAnnotation]
	nextBeta, nextBetaPresent := next.GetAnnotations()[corev1.BetaStorageClassAnnotation]

	if curBeta == nextBeta {
		return false
	}

	// Kubernetes permits migrating a PVC from the beta annotation to
	// spec.storageClassName when spec.storageClassName was previously nil.
	if !curSpecSet && nextSpecSet && !nextBetaPresent && curBeta == nextSpec {
		return false
	}

	return true
}

func pvcStorageClassTransition(cur, next *unstructured.Unstructured) (nextSC string, assigning, immutable bool) {
	curSpec, curSpecSet := pvcSpecStorageClass(cur)
	nextSpec, nextSpecSet := pvcSpecStorageClass(next)

	if curSpecSet && (!nextSpecSet || curSpec != nextSpec) {
		return "", false, true
	}

	if pvcBetaAnnotationImmutable(cur, next, curSpecSet, nextSpecSet, nextSpec) {
		return "", false, true
	}

	curSC := pvcStorageClassName(cur)
	nextSC = pvcStorageClassName(next)

	return nextSC, curSC == "" && nextSC != "", false
}

// checkPVCResizeQuotaLocked enforces PVC storage quota increases (and
// nil-to-class storage class assignments) on update or patch without mutating
// status.used. Callers hold s.mu and call releaseQuotaLocked after storing a
// successful update.
func (s *ClusterState) checkPVCResizeQuotaLocked(namespace string, cur, next *unstructured.Unstructured) *metav1.Status {
	nextSC, assigningClass, immutable := pvcStorageClassTransition(cur, next)
	if immutable {
		return pvcStorageClassImmutableStatus(next.GetName())
	}

	store := s.reg.stores[regKey("", "v1", "resourcequotas")]
	if store == nil {
		return nil
	}

	curQty, _ := pvcStorageRequest(cur)
	nextQty, nextSpec := pvcStorageRequest(next)

	for _, obj := range sortedQuotasInNamespace(store, namespace) {
		hard, _, err := unstructured.NestedStringMap(obj.Object, "spec", "hard")
		if err != nil || hard == nil {
			continue
		}

		if status := s.checkOnePVCResizeQuotaLocked(
			obj, hard, nextSC, assigningClass, curQty, nextQty, nextSpec, next.GetName(),
		); status != nil {
			return status
		}
	}

	return nil
}

func (s *ClusterState) checkOnePVCResizeQuotaLocked(
	quota *unstructured.Unstructured, hard map[string]string, sc string, assigningClass bool,
	curQty, nextQty resource.Quantity, nextSpec bool, pvcName string,
) *metav1.Status {
	storageKeys := matchingPVCStorageKeys(hard, sc)
	if len(storageKeys) > 0 && !nextSpec {
		return quotaMissingResourcesStatus(resourcePVCs, pvcName, quota.GetName(), storageKeys)
	}

	delta := nextQty.DeepCopy()
	delta.Sub(curQty)

	for _, k := range sortedKeys(hard) {
		req, check := pvcUpdateDelta(k, sc, assigningClass, nextQty, delta)
		if !check {
			continue
		}

		limit, err := resource.ParseQuantity(hard[k])
		if err != nil {
			continue
		}

		used, _ := s.quotaUsedQuantityLocked(quota.GetNamespace(), k, nil)
		after := used.DeepCopy()
		after.Add(req)

		if after.Cmp(limit) > 0 {
			return quotaQuantityExceededStatus(resourcePVCs, pvcName, quota.GetName(), k, req, used, limit)
		}
	}

	return nil
}

func pvcUpdateDelta(
	key, sc string, assigningClass bool, nextQty, delta resource.Quantity,
) (req resource.Quantity, check bool) {
	keySC, isStorage, isCount := pvcStorageClassForKey(key)

	if isStorage && (keySC == "" || keySC == sc) {
		if assigningClass && keySC != "" {
			return nextQty.DeepCopy(), nextQty.Sign() > 0
		}

		return delta, delta.Sign() > 0
	}

	if assigningClass && isCount && keySC == sc && keySC != "" {
		return *resource.NewQuantity(1, resource.DecimalSI), true
	}

	return resource.Quantity{}, false
}

func matchingPVCStorageKeys(hard map[string]string, sc string) []string {
	var out []string

	for _, k := range sortedKeys(hard) {
		keySC, isStorage, _ := pvcStorageClassForKey(k)
		if isStorage && (keySC == "" || keySC == sc) {
			out = append(out, k)
		}
	}

	return out
}

// quotaEnforce checks each quota in matches: missing required resources are
// reported per quota before exceeded hard limits.
func quotaEnforce(resourcePlural, objName string, matches []quotaMatch) *metav1.Status {
	byQuota := make(map[string][]quotaMatch)

	var order []string

	for i := range matches {
		m := &matches[i]
		name := m.obj.GetName()

		if _, seen := byQuota[name]; !seen {
			order = append(order, name)
		}

		byQuota[name] = append(byQuota[name], *m)
	}

	sort.Strings(order)

	for _, name := range order {
		if status := enforceOneQuota(resourcePlural, objName, name, byQuota[name]); status != nil {
			return status
		}
	}

	return nil
}

func enforceOneQuota(resourcePlural, objName, quotaName string, matches []quotaMatch) *metav1.Status {
	var missing []string

	for i := range matches {
		if !matches[i].specified {
			missing = append(missing, matches[i].key)
		}
	}

	if len(missing) > 0 {
		return quotaMissingResourcesStatus(resourcePlural, objName, quotaName, missing)
	}

	var exceeded []quotaExceededItem

	for i := range matches {
		m := &matches[i]

		limit, err := resource.ParseQuantity(m.hardValue)
		if err != nil {
			continue
		}

		next := m.used.DeepCopy()
		next.Add(m.requested)

		if next.Cmp(limit) > 0 {
			exceeded = append(exceeded, quotaExceededItem{
				key: m.key, requested: m.requested, used: m.used, limit: limit,
			})
		}
	}

	if len(exceeded) > 0 {
		return quotaQuantitiesExceededStatus(resourcePlural, objName, quotaName, exceeded)
	}

	return nil
}

// releaseQuotaLocked recomputes every matching ResourceQuota's status.used for
// kind/resourcePlural from live objects in namespace, after an object has been
// removed or a Pod/PVC has changed. Recompute-from-live (rather than decrement)
// keeps usage accurate even when a cascade removed several objects at once.
// Callers hold s.mu and must call this AFTER the store has changed.
func (s *ClusterState) releaseQuotaLocked(namespace, kind, resourcePlural string) {
	store := s.reg.stores[regKey("", "v1", "resourcequotas")]
	if store == nil {
		return
	}

	group := s.quotaGroupLocked(kind, resourcePlural)
	countKeys := quotaHardKeys(resourcePlural, group)

	for _, obj := range sortedQuotasInNamespace(store, namespace) {
		hard, _, err := unstructured.NestedStringMap(obj.Object, "spec", "hard")
		if err != nil || hard == nil {
			continue
		}

		scopes := quotaScopes(obj)
		updates := make(map[string]string)

		for k := range hard {
			if !quotaKeyTracksResource(k, kind, resourcePlural, group, countKeys) {
				continue
			}

			if qty, ok := s.quotaUsedQuantityLocked(namespace, k, scopes); ok {
				updates[k] = qty.String()
			}
		}

		s.syncQuotaUsedLocked(store, obj, updates)
	}
}

func quotaKeyTracksResource(key, kind, resourcePlural, group string, countKeys []string) bool {
	if slices.Contains(countKeys, key) {
		return true
	}

	if kind == kindPod {
		if _, _, ok := podComputeSpec(key); ok {
			return true
		}
	}

	if resourcePlural == resourcePVCs && group == "" {
		_, isStorage, isCount := pvcStorageClassForKey(key)
		return isStorage || isCount
	}

	return false
}

// reconcileResourceQuota fills a created or changed quota's status from the
// objects already in its namespace: status.hard mirrors spec.hard, and
// status.used has the live count or quantity sum of every tracked hard key.
// Unknown keys (such as extended resources) get no used entry.
func reconcileResourceQuota(s *ClusterState, obj *unstructured.Unstructured) {
	hard, _, err := unstructured.NestedStringMap(obj.Object, "spec", "hard")
	if err != nil {
		return
	}

	used := make(map[string]string, len(hard))
	scopes := quotaScopes(obj)

	for key := range hard {
		if qty, ok := s.quotaUsedQuantityLocked(obj.GetNamespace(), key, scopes); ok {
			used[key] = qty.String()
		}
	}

	_ = unstructured.SetNestedStringMap(obj.Object, hard, "status", "hard")
	_ = unstructured.SetNestedStringMap(obj.Object, used, "status", "used")
}

// quotaMatch is one ResourceQuota object whose hard map references the
// resource being created, via hard key key with the raw configured value. used
// is the live count or quantity sum and requested is the incoming delta.
type quotaMatch struct {
	obj       *unstructured.Unstructured
	key       string
	hardValue string
	scopes    []quotaScope
	used      resource.Quantity
	requested resource.Quantity
	specified bool
	isCount   bool
}

func sortedQuotasInNamespace(store *registryStore, namespace string) []*unstructured.Unstructured {
	var out []*unstructured.Unstructured

	for _, obj := range store.items {
		if obj.GetNamespace() == namespace {
			out = append(out, obj)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].GetName() < out[j].GetName() })

	return out
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// matchingQuotasForObjectLocked finds every quota match in namespace whose
// spec.hard applies to (kind, resourcePlural, obj), sorted deterministically.
// Callers hold s.mu.
func (s *ClusterState) matchingQuotasForObjectLocked(
	store *registryStore, namespace, kind, resourcePlural, group string, obj any,
) []quotaMatch {
	countKeys := quotaHardKeys(resourcePlural, group)
	pod, _ := obj.(*corev1.Pod)
	pvc, _ := obj.(*unstructured.Unstructured)

	var matches []quotaMatch

	for _, quota := range sortedQuotasInNamespace(store, namespace) {
		hard, _, err := unstructured.NestedStringMap(quota.Object, "spec", "hard")
		if err != nil || hard == nil {
			continue
		}

		scopes := quotaScopes(quota)

		for _, k := range sortedKeys(hard) {
			if m, ok := s.matchQuotaKeyLocked(quota, scopes, k, hard[k], kind, resourcePlural, group, countKeys, pod, pvc); ok {
				matches = append(matches, m)
			}
		}
	}

	return matches
}

func (s *ClusterState) matchQuotaKeyLocked(
	quota *unstructured.Unstructured, scopes []quotaScope, key, hardValue, kind, resourcePlural, group string,
	countKeys []string, pod *corev1.Pod, pvc *unstructured.Unstructured,
) (quotaMatch, bool) {
	if slices.Contains(countKeys, key) {
		used, _ := s.quotaUsedQuantityLocked(quota.GetNamespace(), key, scopes)

		return quotaMatch{
			obj: quota, key: key, hardValue: hardValue, scopes: scopes,
			used: used, requested: *resource.NewQuantity(1, resource.DecimalSI), specified: true, isCount: true,
		}, true
	}

	if kind == kindPod && pod != nil {
		if resName, isLimit, ok := podComputeSpec(key); ok {
			req, spec := podEffectiveCompute(pod, resName, isLimit)
			used, _ := s.quotaUsedQuantityLocked(quota.GetNamespace(), key, scopes)

			return quotaMatch{
				obj: quota, key: key, hardValue: hardValue, scopes: scopes,
				used: used, requested: req, specified: spec,
			}, true
		}
	}

	if resourcePlural == resourcePVCs && group == "" && pvc != nil {
		return s.matchPVCQuotaKeyLocked(quota, scopes, key, hardValue, pvc)
	}

	return quotaMatch{}, false
}

func (s *ClusterState) matchPVCQuotaKeyLocked(
	quota *unstructured.Unstructured, scopes []quotaScope, key, hardValue string, pvc *unstructured.Unstructured,
) (quotaMatch, bool) {
	keySC, isStorage, isCount := pvcStorageClassForKey(key)
	if !isStorage && !isCount {
		return quotaMatch{}, false
	}

	if keySC != "" && pvcStorageClassName(pvc) != keySC {
		return quotaMatch{}, false
	}

	used, _ := s.quotaUsedQuantityLocked(quota.GetNamespace(), key, scopes)
	if isCount {
		return quotaMatch{
			obj: quota, key: key, hardValue: hardValue, scopes: scopes,
			used: used, requested: *resource.NewQuantity(1, resource.DecimalSI), specified: true, isCount: true,
		}, true
	}

	req, spec := pvcStorageRequest(pvc)

	return quotaMatch{
		obj: quota, key: key, hardValue: hardValue, scopes: scopes,
		used: used, requested: req, specified: spec,
	}, true
}

// quotaUsedQuantityLocked returns the live count or quantity sum in namespace
// for a hard key under a quota with scopes. ok is false for untracked keys.
// Callers hold s.mu.
func (s *ClusterState) quotaUsedQuantityLocked(namespace, key string, scopes []quotaScope) (qty resource.Quantity, ok bool) {
	if resName, isLimit, tracked := podComputeSpec(key); tracked {
		return sumPodComputeLocked(s.pods, namespace, resName, isLimit, scopes), true
	}

	if sc, isStorage, isCount := pvcStorageClassForKey(key); isStorage || isCount {
		pvcStore := s.reg.stores[regKey("", "v1", resourcePVCs)]
		if isStorage {
			return sumPVCStorageLocked(pvcStore, namespace, sc), true
		}

		return *resource.NewQuantity(int64(countPVCStorageClassLocked(pvcStore, namespace, sc)), resource.DecimalSI), true
	}

	count, tracked := s.quotaUsedLocked(namespace, key, scopes)
	if !tracked {
		return resource.Quantity{}, false
	}

	return *resource.NewQuantity(int64(count), resource.DecimalSI), true
}

// quotaHardKeys returns the hard-map keys a quota could use to reference
// resourcePlural: the legacy bare-plural alias (if this is one of the
// grandfathered core kinds) plus the generic "count/<plural>[.<group>]" form.
func quotaHardKeys(resourcePlural, group string) []string {
	keys := []string{quotaCountKey(resourcePlural, group)}
	if group == "" && legacyQuotaResources[resourcePlural] {
		keys = append(keys, resourcePlural)
	}

	return keys
}

func quotaCountKey(resourcePlural, group string) string {
	if group == "" {
		return quotaCountPrefix + resourcePlural
	}

	return quotaCountPrefix + resourcePlural + "." + group
}

// quotaGroupLocked returns the API group of a kind ("" for core), which the
// "count/<plural>.<group>" keys name. Callers hold s.mu.
func (s *ClusterState) quotaGroupLocked(kind, resourcePlural string) string {
	if kind == kindPod {
		return ""
	}

	for _, st := range s.reg.stores {
		if st.def.plural == resourcePlural {
			return st.def.group
		}
	}

	switch resourcePlural {
	case resourceDeployments:
		return apiGroupApps
	case resourcePDBs:
		return apiGroupPolicy
	default:
		return ""
	}
}

// quotaUsedLocked returns the number of live objects in namespace that the hard
// key counts under a quota with the given scopes. ok is false for a key that
// counts no objects of a served kind, such as requests.cpu. Callers hold s.mu.
func (s *ClusterState) quotaUsedLocked(namespace, key string, scopes []quotaScope) (used int, ok bool) {
	name, generic := strings.CutPrefix(key, quotaCountPrefix)
	if !generic && !legacyQuotaResources[key] {
		return 0, false
	}

	if name == resourcePods {
		return s.countQuotaPodsLocked(namespace, key, scopes), true
	}

	if count, typed := s.countTypedLocked(namespace, name); typed {
		return count, true
	}

	plural, group, _ := strings.Cut(name, ".")

	for _, st := range s.reg.stores {
		if st.def.plural == plural && st.def.group == group {
			return countInNamespace(st.items, namespace), true
		}
	}

	return 0, false
}

func (s *ClusterState) countQuotaPodsLocked(namespace, key string, scopes []quotaScope) int {
	count := 0

	for _, p := range s.pods {
		if p.Namespace == namespace && quotaCountsPod(p, key, scopes) {
			count++
		}
	}

	return count
}

// countTypedLocked counts the objects of the kinds other than Pod that have
// their own map instead of a registry store. name is "<plural>[.<group>]".
func (s *ClusterState) countTypedLocked(namespace, name string) (count int, ok bool) {
	switch name {
	case resourceConfigMaps:
		return countInNamespace(s.configMaps, namespace), true
	case resourceSecrets:
		return countInNamespace(s.secrets, namespace), true
	case resourceServices:
		return countInNamespace(s.services, namespace), true
	case resourceEndpoints:
		return countInNamespace(s.endpoints, namespace), true
	case resourceServiceAccounts:
		return countInNamespace(s.serviceAccounts, namespace), true
	case resourceDeployments + "." + apiGroupApps:
		return countInNamespace(s.deployments, namespace), true
	case resourcePDBs + "." + apiGroupPolicy:
		return countInNamespace(s.pdbs, namespace), true
	default:
		return 0, false
	}
}

func countInNamespace[T metav1.Object](items map[string]T, namespace string) int {
	count := 0

	for _, obj := range items {
		if obj.GetNamespace() == namespace {
			count++
		}
	}

	return count
}

// syncQuotaUsedLocked writes updates into the quota's status.used (mirroring
// spec.hard into status.hard, as a real quota controller does) and publishes
// one EventModified to the resourcequotas watch if any value changed.
// Callers hold s.mu.
func (s *ClusterState) syncQuotaUsedLocked(store *registryStore, obj *unstructured.Unstructured, updates map[string]string) {
	if len(updates) == 0 {
		return
	}

	used, _, err := unstructured.NestedStringMap(obj.Object, "status", "used")
	if err != nil || used == nil {
		used = map[string]string{}
	}

	changed := false

	for k, v := range updates {
		if used[k] != v {
			used[k] = v
			changed = true
		}
	}

	if !changed {
		return
	}

	if hard, _, err := unstructured.NestedStringMap(obj.Object, "spec", "hard"); err == nil && hard != nil {
		_ = unstructured.SetNestedStringMap(obj.Object, hard, "status", "hard")
	}

	_ = unstructured.SetNestedStringMap(obj.Object, used, "status", "used")

	s.stampRegistryRVLocked(obj)
	store.watch.publish(EventModified, obj.GetNamespace(), *obj.DeepCopy())
}
