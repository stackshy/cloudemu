package kubernetes

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// Pod-owning controller kinds matched on a Pod's controller ownerReference.
const (
	kindReplicaSet  = "ReplicaSet"
	kindStatefulSet = "StatefulSet"
)

// servePods dispatches /api/v1/{namespaces/{ns}/pods|pods} requests.
//
// Per-resource files share the dispatch shape on purpose; each resource keeps
// its quirks (Service ClusterIP, Secret StringData merge) close to its type.
//
//nolint:dupl // per-resource dispatch shape; see comment above.
func (s *ClusterState) servePods(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup != "" || route.APIVersion != apiVersionV1 {
		writeNotFound(w, "k8s api: pods are only served at /api/v1")

		return
	}

	if route.Namespace == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, "k8s api: pods cluster-wide: method not allowed: "+r.Method)

			return
		}

		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchPods(w, r, "")

			return
		}

		s.listPodsAllNamespaces(w, r)

		return
	}

	if !s.namespaceExists(route.Namespace) {
		writeNotFound(w, "k8s api: namespace not found: "+route.Namespace)

		return
	}

	if route.Name == "" {
		s.servePodCollection(w, r, route.Namespace)

		return
	}

	s.servePodItem(w, r, route.Namespace, route.Name)
}

func (s *ClusterState) servePodCollection(w http.ResponseWriter, r *http.Request, namespace string) {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchPods(w, r, namespace)

			return
		}

		s.listPods(w, r, namespace)
	case http.MethodPost:
		s.createPod(w, r, namespace)
	default:
		writeMethodNotAllowed(w, "k8s api: pods collection: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) watchPods(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wPods, namespace, "v1", "Pod",
		func() []corev1.Pod { return s.collectPodsLocked(namespace) })
}

func (s *ClusterState) servePodItem(w http.ResponseWriter, r *http.Request, namespace, name string) {
	switch r.Method {
	case http.MethodGet:
		s.getPod(w, r, namespace, name)
	case http.MethodPut:
		s.updatePod(w, r, namespace, name)
	case http.MethodPatch:
		s.patchPod(w, r, namespace, name)
	case http.MethodDelete:
		s.deletePod(w, r, namespace, name)
	default:
		writeMethodNotAllowed(w, "k8s api: pod item: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) createPod(w http.ResponseWriter, r *http.Request, namespace string) {
	var in corev1.Pod
	if !readJSON(w, r, &in) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.createPodLocked(w, r, namespace, &in)
}

// createPodLocked runs the shared Pod create path for POST and for a
// server-side apply to a Pod that does not exist yet. Callers hold s.mu.
func (s *ClusterState) createPodLocked(w http.ResponseWriter, r *http.Request, namespace string, in *corev1.Pod) {
	if in.Name == "" {
		writeBadRequest(w, "k8s api: pod: metadata.name is required")

		return
	}

	if rejectURLMismatch(w, "", in.Namespace, "", namespace) {
		return
	}

	in.Namespace = namespace

	key := podKey(namespace, in.Name)

	if _, ok := s.pods[key]; ok {
		writeAlreadyExists(w, "k8s api: pod already exists: "+key)

		return
	}

	// LimitRange defaulting/validation runs before dry-run so the echoed object
	// reflects applied defaults.
	if status := s.applyLimitRange(namespace, in); status != nil {
		writeJSON(w, int(status.Code), status)

		return
	}

	s.stamp(&in.ObjectMeta, r)
	in.TypeMeta = metav1.TypeMeta{Kind: kindPod, APIVersion: "v1"}

	// Admission webhooks (opt-in) validate/mutate before dry-run echoes or the
	// object is persisted.
	if handled := s.admit(w, opCreate, gvrPods(), in); handled {
		return
	}

	if isDryRun(r) {
		// A dry-run must still report the 403 a real create would when the
		// namespace is at its Pod quota: check (without reserving) before echo.
		if status := s.checkQuotaLocked(namespace, "Pod", resourcePods); status != nil {
			writeJSON(w, int(status.Code), status)

			return
		}

		writeJSON(w, http.StatusCreated, in)

		return
	}

	// Quota is checked AND reserved only on a real (non-dry-run) create, so a
	// dry-run never consumes quota.
	if status := s.checkAndReserveQuota(namespace, "Pod", resourcePods); status != nil {
		writeJSON(w, int(status.Code), status)

		return
	}

	pod := *in
	addDefaultTolerationSeconds(&pod.Spec)
	s.materializeNewPodLocked(&pod)

	s.pods[key] = &pod
	// A new Pod may satisfy a Service selector, so refresh endpoints.
	s.resyncEndpointsForNamespaceLocked(namespace)
	s.wPods.publish(EventAdded, namespace, *pod.DeepCopy())
	s.processNoExecuteLocked()
	writeJSON(w, http.StatusCreated, &pod)
}

// materializeNewPodLocked drives a freshly-created Pod to its initial state.
// cloudemu has no kubelet: a caller-supplied terminal phase (Succeeded/Failed)
// is preserved; with opt-in lifecycle progression the Pod starts Pending and
// advances on Tick(); otherwise it is driven straight to Running (synthetic IP,
// ready containers) so it behaves like a scheduled Pod.
func (s *ClusterState) materializeNewPodLocked(pod *corev1.Pod) {
	switch {
	case pod.Status.Phase != "":
		s.markPodRunningLocked(pod)
	case s.lifecycleProgression:
		s.initPendingPodLocked(pod)
	default:
		s.markPodRunningLocked(pod)
	}
}

func (s *ClusterState) listPods(w http.ResponseWriter, r *http.Request, namespace string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := s.collectPodsLocked(namespace)

	items, cont, ok := listPage(s, items, w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.PodList{
		TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) listPodsAllNamespaces(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := s.collectPodsLocked("")

	items, cont, ok := listPage(s, items, w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.PodList{
		TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) collectPodsLocked(namespace string) []corev1.Pod {
	keys := make([]string, 0, len(s.pods))

	for k := range s.pods {
		if namespace == "" || strings.HasPrefix(k, namespace+"/") {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	items := make([]corev1.Pod, 0, len(keys))
	for _, k := range keys {
		items = append(items, *s.pods[k].DeepCopy())
	}

	return items
}

func (s *ClusterState) getPod(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	pod, ok := s.pods[podKey(namespace, name)]
	if !ok {
		writeNotFound(w, "k8s api: pod not found: "+namespace+"/"+name)

		return
	}

	s.writeObject(w, r, pod.DeepCopy())
}

func (s *ClusterState) updatePod(w http.ResponseWriter, r *http.Request, namespace, name string) {
	var in corev1.Pod
	if !readJSON(w, r, &in) {
		return
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if rejectUpdateMismatch(w, in.Name, in.Namespace, name, namespace) {
		return
	}

	key := podKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.pods[key]
	if !ok {
		writeNotFound(w, "k8s api: pod not found: "+key)

		return
	}

	if enforcePodNodeNameImmutable(w, cur, &in) {
		return
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForRequestLocked(r)
	in.TypeMeta = cur.TypeMeta
	// deletionTimestamp is server-owned, so preserve it across a PUT.
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds
	// A plain PUT takes/shares ownership: preserve prior managedFields and record
	// an Update entry for this fieldManager covering the fields it set.
	in.ManagedFields = upsertTypedUpdateEntry(cur.ManagedFields, updateFieldManager(r),
		ownedLeaves(objectMap(&in)), apiVersionV1, s.now())

	if rejectNewFinalizers(w, "", "Pod", cur, &in) {
		return
	}

	if isDryRun(r) {
		writeJSON(w, http.StatusOK, &in)

		return
	}

	// Last finalizer removed on a Terminating Pod → complete the delete.
	if finalizersDrained(&in.ObjectMeta) {
		delete(s.pods, key)
		s.releaseQuotaLocked(namespace, "Pod", resourcePods)
		s.resyncEndpointsForNamespaceLocked(namespace)
		s.wPods.publish(EventDeleted, namespace, *in.DeepCopy())
		s.syncPodOwnerLocked(&in)
		writeJSON(w, http.StatusOK, &in)

		return
	}

	pod := in
	// A spec-only PUT (no status) must not drop the Pod out of Running, so keep it
	// materialized like createPod does.
	if pod.Status.Phase == "" {
		s.markPodRunningLocked(&pod)
	}

	s.pods[key] = &pod
	// Labels may have changed to (no longer) match a Service selector.
	s.resyncEndpointsForNamespaceLocked(namespace)
	s.wPods.publish(EventModified, namespace, *pod.DeepCopy())
	writeJSON(w, http.StatusOK, &pod)
}

// enforcePodNodeNameImmutable applies kubernetes spec.nodeName immutability on a
// Pod replace. An empty incoming nodeName carries the stored binding forward (a
// spec-only PUT must not unschedule an already-bound Pod); a non-empty change to
// a bound Pod is rejected with 422 Invalid, matching the real apiserver. Returns
// true when it wrote a rejection and the caller must stop.
func enforcePodNodeNameImmutable(w http.ResponseWriter, cur, in *corev1.Pod) bool {
	if cur.Spec.NodeName == "" || in.Spec.NodeName == cur.Spec.NodeName {
		return false
	}

	if in.Spec.NodeName == "" {
		in.Spec.NodeName = cur.Spec.NodeName

		return false
	}

	writeInvalid(w, kindPod, in.Name,
		fmt.Sprintf("Pod %q is invalid: spec.nodeName: Forbidden: field is immutable", in.Name),
		[]metav1.StatusCause{{
			Type:    causeTypeFieldValueForbidden,
			Message: "field is immutable",
			Field:   "spec.nodeName",
		}})

	return true
}

// Patch flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
func (s *ClusterState) patchPod(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := podKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	isApply := r.Header.Get("Content-Type") == contentTypeApplyPatch

	cur, ok := s.pods[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if isApply {
			in, aok := serverSideApplyTyped(s, w, r, apiVersionV1,
				&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if !aok {
				return
			}

			in.Name = name
			s.createPodLocked(w, r, namespace, in)

			return
		}

		writeNotFound(w, "k8s api: pod not found: "+key)

		return
	}

	patched, ok := applyOrPatchTyped(s, w, r, apiVersionV1, cur)
	if !ok {
		return
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if rejectUpdateMismatch(w, patched.Name, patched.Namespace, name, namespace) {
		return
	}

	// spec.nodeName is immutable once bound, for patches as for PUT.
	if enforcePodNodeNameImmutable(w, cur, patched) {
		return
	}

	patched.ResourceVersion = s.rvForRequestLocked(r)
	// Server-owned metadata: a merge-patch nulling deletionTimestamp (RFC 7396)
	// must not resurrect a Terminating Pod, so carry it (and uid/creation) forward,
	// mirroring updatePod.
	patched.DeletionTimestamp, patched.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds
	patched.UID = cur.UID
	patched.CreationTimestamp = cur.CreationTimestamp
	// A non-apply patch takes/shares ownership: record an Update entry covering
	// the fields it changed. An apply-patch already carries the managedFields the
	// SSA engine computed (its Apply entry), so leave those as they are.
	if !isApply {
		patched.ManagedFields = upsertTypedUpdateEntry(cur.ManagedFields, updateFieldManager(r),
			changedLeaves(objectMap(cur), objectMap(patched)), apiVersionV1, s.now())
	}

	if rejectNewFinalizers(w, "", "Pod", cur, patched) {
		return
	}

	if isDryRun(r) {
		writeJSON(w, http.StatusOK, patched)

		return
	}

	// A patch removing the last finalizer from a Terminating Pod completes the
	// delete (patch inherits cur's deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.pods, key)
		s.releaseQuotaLocked(namespace, "Pod", resourcePods)
		s.resyncEndpointsForNamespaceLocked(namespace)
		s.wPods.publish(EventDeleted, namespace, *patched.DeepCopy())
		s.syncPodOwnerLocked(patched)
		writeJSON(w, http.StatusOK, patched)

		return
	}

	s.pods[key] = patched
	// A patch may have changed labels that match a Service selector.
	s.resyncEndpointsForNamespaceLocked(namespace)
	s.wPods.publish(EventModified, namespace, *patched.DeepCopy())
	writeJSON(w, http.StatusOK, patched)
}

func (s *ClusterState) deletePod(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := podKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	pod, ok := s.pods[key]
	if !ok {
		writeNotFound(w, "k8s api: pod not found: "+key)

		return
	}

	if !checkPreconditions(w, r, "Pod", pod) {
		return
	}

	if isDryRun(r) {
		writeJSON(w, http.StatusOK, pod.DeepCopy())

		return
	}

	s.deletePodRequestLocked(r, pod)
	writeJSON(w, http.StatusOK, pod.DeepCopy())
}

// deletePodLocked is the one Pod deletion path shared by the API delete and the
// taint-eviction controller. A Pod with finalizers goes Terminating and is
// removed only when the last finalizer is dropped; with lifecycle progression
// on, a delete puts the Pod into a staged Terminating state reaped by a later
// Tick(); otherwise it is removed at once, releasing its quota and refreshing
// Service endpoints. Callers hold s.mu.
func (s *ClusterState) deletePodLocked(pod *corev1.Pod) {
	namespace := pod.Namespace

	if s.markForDeletion(&pod.ObjectMeta) {
		pod.ResourceVersion = s.nextClusterRVLocked()
		s.wPods.publish(EventModified, namespace, *pod.DeepCopy())

		return
	}

	if s.lifecycleProgression && pod.DeletionTimestamp == nil {
		s.beginTerminatingLocked(pod)
		s.resyncEndpointsForNamespaceLocked(namespace)

		return
	}

	delete(s.pods, podKey(namespace, pod.Name))
	// A quota-counted Pod going away must drop status.used back to the live count.
	s.releaseQuotaLocked(namespace, "Pod", resourcePods)
	// A Service may have been pointing at this Pod, so refresh its endpoints.
	s.resyncEndpointsForNamespaceLocked(namespace)
	s.wPods.publish(EventDeleted, namespace, *pod.DeepCopy())
	// The owning controller replaces the Pod and refreshes its status now.
	s.reconcilePodOwnerLocked(pod)
}

// reconcilePodOwnerLocked re-runs the controller that owned a Pod just removed
// (ReplicaSet, StatefulSet or DaemonSet) so the replacement is created and the
// owner's status shows the gap at once, not at its next write. A ReplicaSet's
// Deployment is reconciled too, since the Deployment owns the status the API
// reports. Callers hold s.mu.
func (s *ClusterState) reconcilePodOwnerLocked(pod *corev1.Pod) {
	ref, ok := controllerOwnerRef(pod.OwnerReferences)
	if !ok {
		return
	}

	plural := ownerPluralOf(ref.Kind)
	if plural == "" {
		return
	}

	st := s.reg.getStore(apiGroupApps, "v1", plural)
	if st == nil || st.def.reconcile == nil {
		return
	}

	owner := registryObjectByUIDLocked(st, ref.UID)
	// An owner marked for deletion (finalizers pending) must not be repopulated.
	if owner == nil || owner.GetDeletionTimestamp() != nil {
		return
	}

	var dep *appsv1.Deployment

	if ref.Kind == kindReplicaSet {
		dep = s.ownerDeploymentLocked(owner)
		if dep != nil && dep.DeletionTimestamp != nil {
			return
		}
	}

	st.def.reconcile(s, owner)
	s.stampRegistryRVLocked(owner)
	st.watch.publish(EventModified, owner.GetNamespace(), *owner.DeepCopy())

	if dep != nil {
		s.reconcileDeploymentLocked(dep)
		s.wDeployments.publish(EventModified, dep.Namespace, *dep.DeepCopy())
	}
}

// ownerDeploymentLocked returns the Deployment that owns a ReplicaSet, or nil.
// Callers hold s.mu.
func (s *ClusterState) ownerDeploymentLocked(rs *unstructured.Unstructured) *appsv1.Deployment {
	for _, dep := range s.deployments {
		if dep.Namespace == rs.GetNamespace() && ownedBy(rs.GetOwnerReferences(), dep.UID) {
			return dep
		}
	}

	return nil
}

// controllerOwnerRef returns the owner reference marked as controller, if any.
func controllerOwnerRef(refs []metav1.OwnerReference) (metav1.OwnerReference, bool) {
	for _, ref := range refs {
		if ref.Controller != nil && *ref.Controller {
			return ref, true
		}
	}

	return metav1.OwnerReference{}, false
}

// ownerPluralOf maps a pod-owning apps/v1 kind to its registry plural, or "".
func ownerPluralOf(kind string) string {
	switch kind {
	case kindReplicaSet:
		return "replicasets"
	case kindStatefulSet:
		return "statefulsets"
	case kindDaemonSet:
		return "daemonsets"
	default:
		return ""
	}
}

// registryObjectByUIDLocked returns the store object with the given UID, or nil.
// Callers hold s.mu.
func registryObjectByUIDLocked(st *registryStore, uid types.UID) *unstructured.Unstructured {
	for _, obj := range st.items {
		if obj.GetUID() == uid {
			return obj
		}
	}

	return nil
}

func podKey(namespace, name string) string {
	return namespace + "/" + name
}

// servePodSubresource serves the pod subresources kubectl reaches for. `log`
// returns synthetic container output (there are no real containers, but a
// clean 200 with a deterministic line keeps `kubectl logs` and log-scraping
// clients working). `exec`/`attach` complete a WebSocket upgrade and run a
// deterministic synthetic session (`kubectl exec` no longer 501s). `portforward`
// still returns a typed 501 Status (deferred) so client-go surfaces a clear
// error rather than a raw connection failure.
func (s *ClusterState) servePodSubresource(w http.ResponseWriter, r *http.Request, route *Route) {
	s.mu.RLock()
	pod, ok := s.pods[podKey(route.Namespace, route.Name)]

	var container string
	if ok {
		container = firstContainerName(pod)
	}
	s.mu.RUnlock()

	if !ok {
		writeNotFound(w, "k8s api: pod not found: "+podKey(route.Namespace, route.Name))

		return
	}

	switch route.Subresource {
	case subresourcePodLog:
		servePodLog(w, r, route, container)
	case subresourcePodExec, subresourcePodAttach:
		serveExecAttach(w, r, route)
	case subresourcePodPortForward:
		writeStreamingUnsupported(w, route)
	case subresourceEviction:
		s.evictPod(w, r, route.Namespace, route.Name)
	default:
		writeNotFound(w, "k8s api: subresource not implemented: pods/"+route.Name+"/"+route.Subresource)
	}
}

// servePodLog writes a deterministic synthetic log line for the requested
// container. Streaming query params (follow, tail, previous) are accepted and
// ignored; the response is a single flush, which kubectl handles fine.
func servePodLog(w http.ResponseWriter, r *http.Request, route *Route, defaultContainer string) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, "k8s api: pods/log: method not allowed: "+r.Method)

		return
	}

	container := r.URL.Query().Get("container")
	if container == "" {
		container = defaultContainer
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	// Response is text/plain (not HTML) and the identifiers are path-derived, so
	// reflecting them carries no XSS risk.
	//nolint:gosec // G705: text/plain log echo, not an HTML sink.
	_, _ = fmt.Fprintf(w, "cloudemu: synthetic log stream for pod %s/%s container %q\n",
		route.Namespace, route.Name, container)
}

// writeStreamingUnsupported returns a typed 501 for pods/portforward, whose
// streaming upgrade cloudemu does not yet implement (deferred).
func writeStreamingUnsupported(w http.ResponseWriter, route *Route) {
	writeStatus(w, http.StatusNotImplemented, metav1.StatusReason("NotImplemented"),
		"k8s api: pods/"+route.Subresource+" requires a streaming connection upgrade cloudemu does not implement")
}

func firstContainerName(pod *corev1.Pod) string {
	if len(pod.Spec.Containers) > 0 {
		return pod.Spec.Containers[0].Name
	}

	return ""
}
