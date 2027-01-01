package kubernetes

import (
	"fmt"
	"strconv"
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
// count against the kind being created. It returns a non-nil Status (403
// Forbidden) when persisting the new object would push any matching quota's
// used count to or past its hard limit; the caller must abandon the create
// and return the Status.
//
// On success (nil return), every ResourceQuota that tracks this resource has
// its status.used bumped to reflect the object about to be persisted, so the
// reservation is atomic with the check under the caller's held s.mu.Lock;
// this method must only be called with that lock already held.
//
// A Pod does not use it, because a stored Pod may not count: its create calls
// checkQuotaLocked, and then releaseQuotaLocked once the Pod is stored.
func (s *ClusterState) checkAndReserveQuota(namespace, kind, resourcePlural string) *metav1.Status {
	store := s.reg.stores[regKey("", "v1", "resourcequotas")]
	if store == nil {
		return nil
	}

	group := s.quotaGroupLocked(kind, resourcePlural)
	matches := s.matchingQuotasLocked(store, namespace, quotaHardKeys(resourcePlural, group))

	if status := quotaEnforce(matches); status != nil {
		return status
	}

	for _, m := range matches {
		s.bumpQuotaUsedLocked(store, m.obj, m.key, m.used+1)
	}

	return nil
}

// checkQuotaLocked is the reservation-free variant used for Pods and on the
// dry-run path: it returns the same 403 a real create would, WITHOUT mutating
// any quota's status.used. A --dry-run=server create against an at-limit
// namespace must report the 403 a real apply would, not a false success.
// Callers hold s.mu.
//
// pod is the Pod being created, and nil for any other kind. A quota whose
// scopes do not select the Pod does not refuse it.
func (s *ClusterState) checkQuotaLocked(namespace, kind, resourcePlural string, pod *corev1.Pod) *metav1.Status {
	store := s.reg.stores[regKey("", "v1", "resourcequotas")]
	if store == nil {
		return nil
	}

	group := s.quotaGroupLocked(kind, resourcePlural)
	matches := quotasSelecting(pod, s.matchingQuotasLocked(store, namespace, quotaHardKeys(resourcePlural, group)))

	return quotaEnforce(matches)
}

// quotaEnforce returns the 403 Status when creating one more object would meet
// or exceed any matching quota's hard limit, else nil.
func quotaEnforce(matches []quotaMatch) *metav1.Status {
	for _, m := range matches {
		limit, err := resource.ParseQuantity(m.hardValue)
		if err != nil {
			continue
		}

		if int64(m.used) >= limit.Value() {
			return quotaExceededStatus(m.obj.GetName(), m.key, int64(m.used), limit.Value())
		}
	}

	return nil
}

// releaseQuotaLocked recomputes every matching ResourceQuota's status.used for
// kind/resourcePlural from the live object count in namespace, after an object
// has been removed or a Pod has been stored. Recompute-from-live (rather than
// decrement) keeps the count correct even when a cascade removed several objects
// at once. Callers hold s.mu and must call this AFTER the store has changed.
func (s *ClusterState) releaseQuotaLocked(namespace, kind, resourcePlural string) {
	store := s.reg.stores[regKey("", "v1", "resourcequotas")]
	if store == nil {
		return
	}

	keys := quotaHardKeys(resourcePlural, s.quotaGroupLocked(kind, resourcePlural))

	for _, m := range s.matchingQuotasLocked(store, namespace, keys) {
		s.bumpQuotaUsedLocked(store, m.obj, m.key, m.used)
	}
}

// reconcileResourceQuota fills a created or changed quota's status from the
// objects already in its namespace: status.hard mirrors spec.hard, and
// status.used has the live count of every hard key that counts objects. Compute
// resources such as requests.cpu are not tracked, so they get no used entry.
func reconcileResourceQuota(s *ClusterState, obj *unstructured.Unstructured) {
	hard, _, err := unstructured.NestedStringMap(obj.Object, "spec", "hard")
	if err != nil {
		return
	}

	used := make(map[string]string, len(hard))
	scopes := quotaScopes(obj)

	for key := range hard {
		if count, ok := s.quotaUsedLocked(obj.GetNamespace(), key, scopes); ok {
			used[key] = strconv.Itoa(count)
		}
	}

	_ = unstructured.SetNestedStringMap(obj.Object, hard, "status", "hard")
	_ = unstructured.SetNestedStringMap(obj.Object, used, "status", "used")
}

// quotaMatch is one ResourceQuota object whose hard map references the
// resource being created, via hard key key with the raw configured value. used
// is the live count of the objects that key counts.
type quotaMatch struct {
	obj       *unstructured.Unstructured
	key       string
	hardValue string
	scopes    []quotaScope
	used      int
}

// matchingQuotasLocked finds every quota in namespace whose spec.hard sets one
// of keys, returning one match per key set. Callers hold s.mu.
func (s *ClusterState) matchingQuotasLocked(store *registryStore, namespace string, keys []string) []quotaMatch {
	var matches []quotaMatch

	for _, obj := range store.items {
		if obj.GetNamespace() != namespace {
			continue
		}

		hard, _, err := unstructured.NestedStringMap(obj.Object, "spec", "hard")
		if err != nil || hard == nil {
			continue
		}

		scopes := quotaScopes(obj)

		for _, k := range keys {
			v, ok := hard[k]
			if !ok {
				continue
			}

			used, _ := s.quotaUsedLocked(namespace, k, scopes)
			matches = append(matches, quotaMatch{obj: obj, key: k, hardValue: v, scopes: scopes, used: used})
		}
	}

	return matches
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

// quotaExceededStatus builds the 403 Forbidden Status a real apiserver
// returns when a create would exceed a ResourceQuota's hard object count. key is
// the hard key that was exceeded, as the quota spells it.
func quotaExceededStatus(quotaName, key string, used, limit int64) *metav1.Status {
	msg := fmt.Sprintf("exceeded quota: %s, requested: %s=1, used: %s=%d, limited: %s=%d",
		quotaName, key, key, used, key, limit)

	return &metav1.Status{
		TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
		Status:   metav1.StatusFailure,
		Code:     statusForbidden,
		Reason:   metav1.StatusReasonForbidden,
		Message:  msg,
	}
}

// bumpQuotaUsedLocked records newUsed under hardKey in the quota's
// status.used (mirroring spec.hard into status.hard, as a real quota
// controller does) and publishes the change to the resourcequotas watch. It
// does nothing when newUsed is already recorded. Callers hold s.mu.
func (s *ClusterState) bumpQuotaUsedLocked(store *registryStore, obj *unstructured.Unstructured, hardKey string, newUsed int) {
	value := strconv.Itoa(newUsed)

	used, _, err := unstructured.NestedStringMap(obj.Object, "status", "used")
	if err != nil || used == nil {
		used = map[string]string{}
	}

	if used[hardKey] == value {
		return
	}

	if hard, _, err := unstructured.NestedStringMap(obj.Object, "spec", "hard"); err == nil && hard != nil {
		_ = unstructured.SetNestedStringMap(obj.Object, hard, "status", "hard")
	}

	used[hardKey] = value
	_ = unstructured.SetNestedStringMap(obj.Object, used, "status", "used")

	s.stampRegistryRVLocked(obj)
	store.watch.publish(EventModified, obj.GetNamespace(), *obj.DeepCopy())
}
