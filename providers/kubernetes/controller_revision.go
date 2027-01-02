package kubernetes

import (
	"reflect"
	"sort"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

const (
	revisionTemplate       = "template"
	revisionData           = "data"
	kindControllerRevision = "ControllerRevision"
	revisionSpec           = "spec"
	controllerRevisions    = "controllerrevisions"
	revisionField          = "revision"
	historyLimitField      = "revisionHistoryLimit"
	kindStatefulSet        = "StatefulSet"
)

// recordControllerRevision keeps the strategic patch that kubectl applies on
// rollback. A rollback promotes the matching revision instead of copying it.
// The registry supplies discovery, watches, garbage collection and snapshots.
func (s *ClusterState) recordControllerRevision(owner *unstructured.Unstructured) string {
	store := s.reg.getStore(apiGroupApps, apiVersionV1, controllerRevisions)
	template, found, _ := unstructured.NestedMap(owner.Object, revisionSpec, revisionTemplate)

	if !found || store == nil {
		return ""
	}

	template["$patch"] = "replace"
	data := map[string]any{revisionSpec: map[string]any{revisionTemplate: template}}
	history := controllerHistory(store, owner)
	current := s.promoteRevision(store, owner, history, data)

	limit, found, _ := unstructured.NestedInt64(owner.Object, revisionSpec, historyLimitField)
	if !found {
		limit = defaultRevisionKeep
		_ = unstructured.SetNestedField(owner.Object, limit, revisionSpec, historyLimitField)
	}

	old := make([]*unstructured.Unstructured, 0, len(history))

	for _, rev := range history {
		if rev != current {
			old = append(old, rev)
		}
	}

	for int64(len(old)) > max(limit, 0) {
		rev := old[0]
		s.reapRegistryObjectLocked(store, objKey(rev.GetNamespace(), rev.GetName()), rev)

		old = old[1:]
	}

	return current.GetName()
}

// seedControllerRevision records the stored template of a workload that has no
// history yet, as after a restore of an older snapshot, so that the first change
// to it can still be undone. Callers hold s.mu.
func (s *ClusterState) seedControllerRevision(st *registryStore, cur *unstructured.Unstructured) {
	if st.def.group != apiGroupApps || (st.def.kind != kindStatefulSet && st.def.kind != kindDaemonSet) {
		return
	}

	store := s.reg.getStore(apiGroupApps, apiVersionV1, controllerRevisions)
	if store == nil || len(controllerHistory(store, cur)) > 0 {
		return
	}

	s.recordControllerRevision(cur.DeepCopy())
}

func controllerHistory(store *registryStore, owner *unstructured.Unstructured) []*unstructured.Unstructured {
	var history []*unstructured.Unstructured

	for _, item := range store.items {
		if item.GetNamespace() == owner.GetNamespace() && item.GetDeletionTimestamp() == nil && metav1.IsControlledBy(item, owner) {
			history = append(history, item)
		}
	}

	sort.Slice(history, func(i, j int) bool {
		return controllerRevisionNumber(history[i]) < controllerRevisionNumber(history[j])
	})

	return history
}

func controllerRevisionNumber(obj *unstructured.Unstructured) int64 {
	n, _, _ := unstructured.NestedInt64(obj.Object, revisionField)
	return n
}

func (s *ClusterState) promoteRevision(store *registryStore, owner *unstructured.Unstructured,
	history []*unstructured.Unstructured, data map[string]any) *unstructured.Unstructured {
	var latest int64
	if len(history) > 0 {
		latest = controllerRevisionNumber(history[len(history)-1])
	}

	for i := len(history) - 1; i >= 0; i-- {
		rev := history[i]
		if !sameRevisionTemplate(rev, data) {
			continue
		}

		if controllerRevisionNumber(rev) != latest {
			rev.Object[revisionField] = latest + 1
			s.stampRegistryRVLocked(rev)
			store.watch.publish(EventModified, owner.GetNamespace(), *rev.DeepCopy())
		}

		return rev
	}

	rev := newControllerRevision(owner, data, latest+1)
	for store.items[objKey(owner.GetNamespace(), rev.GetName())] != nil {
		rev.SetName(owner.GetName() + "-" + shortID())
	}

	rev.SetCreationTimestamp(s.now())
	s.stampRegistryRVLocked(rev)
	store.items[objKey(owner.GetNamespace(), rev.GetName())] = rev
	store.watch.publish(EventAdded, owner.GetNamespace(), *rev.DeepCopy())

	return rev
}

func newControllerRevision(owner *unstructured.Unstructured, data map[string]any, number int64) *unstructured.Unstructured {
	rev := &unstructured.Unstructured{Object: map[string]any{
		revisionData: data, revisionField: number,
	}}
	rev.SetAPIVersion(apiVersionAppsV1)
	rev.SetKind(kindControllerRevision)
	rev.SetName(owner.GetName() + "-" + podTemplateHash(podTemplateFromUnstructured(owner)))
	rev.SetNamespace(owner.GetNamespace())
	rev.SetUID(types.UID(newUID()))
	rev.SetOwnerReferences([]metav1.OwnerReference{ownerRefOf(owner)})
	labels, _, _ := unstructured.NestedStringMap(owner.Object, revisionSpec, revisionTemplate, "metadata", "labels")
	rev.SetLabels(labels)

	if cause := owner.GetAnnotations()[annChangeCause]; cause != "" {
		rev.SetAnnotations(map[string]string{annChangeCause: cause})
	}

	return rev
}

// Strategic patches from kubectl set image and rollout undo need the apps/v1
// merge keys and the template replacement directive.
func patchWorkload(req *Request, current []byte, kind string) (*unstructured.Unstructured, error) {
	var merged []byte

	var err error
	if kind == kindDaemonSet {
		merged, err = applyPatchBytes(req.PatchType, current, req.Body, &appsv1.DaemonSet{})
	} else {
		merged, err = applyPatchBytes(req.PatchType, current, req.Body, &appsv1.StatefulSet{})
	}

	if err != nil {
		return nil, err
	}

	return decodeUnstructured(merged)
}

// Typed clients can round-trip omitted fields as empty resources or null
// creation timestamps. Compare typed values while retaining the original patch.
func sameRevisionTemplate(rev *unstructured.Unstructured, data map[string]any) bool {
	if reflect.DeepEqual(rev.Object[revisionData], data) {
		return true
	}

	stored, _ := rev.Object[revisionData].(map[string]any)
	left, ok := revisionPodTemplate(stored)

	if !ok {
		return false
	}

	right, ok := revisionPodTemplate(data)

	return ok && equality.Semantic.DeepEqual(left, right)
}

func revisionPodTemplate(data map[string]any) (*corev1.PodTemplateSpec, bool) {
	obj, found, _ := unstructured.NestedMap(data, revisionSpec, revisionTemplate)
	if !found {
		return nil, false
	}

	delete(obj, "$patch")

	tmpl := &corev1.PodTemplateSpec{}
	err := runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(obj, tmpl, true)

	return tmpl, err == nil
}

func validateRevisionData(cur, next *unstructured.Unstructured) error {
	if reflect.DeepEqual(cur.Object[revisionData], next.Object[revisionData]) {
		return nil
	}

	const immutable = "field is immutable"

	cause := Cause{Type: metav1.CauseTypeFieldValueInvalid, Field: revisionData, Message: immutable}

	return invalid(kindControllerRevision, cur.GetName(), revisionData+": "+immutable, []Cause{cause})
}
