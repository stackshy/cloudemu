package kubernetes

import (
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// causeTypeFieldValueForbidden mirrors the field.ErrorTypeForbidden cause the
// apiserver emits for an immutable-field violation. apimachinery's metav1 does
// not export a constant for this value (only the internal field package does),
// so it is spelled here to match the wire.
const causeTypeFieldValueForbidden metav1.CauseType = "FieldValueForbidden"

// doPods serves /api/v1/{namespaces/{ns}/pods|pods}.
func (s *ClusterState) doPods(req *Request) (*Result, error) {
	return s.doNamespaced(req, &namespacedKind{
		plural: resourcePods, item: "pod item",
		list: s.listPods, create: s.createPod, get: s.getPod,
		update: s.updatePod, patch: s.patchPod, del: s.deletePod,
	})
}

func (s *ClusterState) createPod(req *Request, namespace string) (*Result, error) {
	var in corev1.Pod
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.createPodLocked(req, namespace, &in)
}

// createPodLocked runs the shared Pod create path for POST and for a
// server-side apply to a Pod that does not exist yet. Callers hold s.mu.
func (s *ClusterState) createPodLocked(req *Request, namespace string, in *corev1.Pod) (*Result, error) {
	if in.Name == "" {
		return nil, badRequest("pod: metadata.name is required")
	}

	if err := urlMismatch("", in.Namespace, "", namespace); err != nil {
		return nil, err
	}

	in.Namespace = namespace

	key := podKey(namespace, in.Name)

	if _, ok := s.pods[key]; ok {
		return nil, objectAlreadyExists("", resourcePods, in.Name)
	}

	// Copy caller-supplied limits to missing requests before LimitRange runs,
	// matching Kubernetes SetDefaults_Pod -> LimitRanger ordering.
	defaultPodRequestsFromLimits(in)

	// LimitRange defaulting/validation runs before dry-run so the echoed object
	// reflects applied defaults.
	if status := s.applyLimitRange(namespace, in); status != nil {
		return nil, statusError(status)
	}

	s.stamp(&in.ObjectMeta, req)
	in.TypeMeta = metav1.TypeMeta{Kind: kindPod, APIVersion: "v1"}

	// Admission webhooks (opt-in) validate/mutate before dry-run echoes or the
	// object is persisted.
	if err := s.admission(req, opCreate, gvrPods(), in); err != nil {
		return nil, err
	}

	// A dry-run must still report the 403 a real create would when the namespace
	// is at its Pod quota. The check itself records nothing.
	if status := s.checkQuotaLocked(namespace, kindPod, resourcePods, in); status != nil {
		return nil, statusError(status)
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy(), Created: true}, nil
	}

	pod := *in
	addDefaultTolerationSeconds(&pod.Spec)
	s.materializeNewPodLocked(&pod)

	s.pods[key] = &pod
	// Counted from the store, because a Pod stored as finished is not in "pods".
	s.releaseQuotaLocked(namespace, kindPod, resourcePods)
	// A new Pod may satisfy a Service selector, so refresh endpoints.
	s.resyncEndpointsForNamespaceLocked(namespace)
	s.wPods.publish(EventAdded, namespace, *pod.DeepCopy())
	s.processNoExecuteLocked()

	return &Result{Object: pod.DeepCopy(), Created: true}, nil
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

func (s *ClusterState) listPods(req *Request, namespace string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := s.collectPodsLocked(namespace)

	items, cont, err := typedPage(s, items, req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&corev1.PodList{
		TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}), nil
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

func (s *ClusterState) getPod(_ *Request, namespace, name string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	pod, ok := s.pods[podKey(namespace, name)]
	if !ok {
		return nil, objectNotFound("", resourcePods, name)
	}

	return typedObject(pod.DeepCopy()), nil
}

func (s *ClusterState) updatePod(req *Request, namespace, name string) (*Result, error) {
	var in corev1.Pod
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if err := updateMismatch(in.Name, in.Namespace, name, namespace); err != nil {
		return nil, err
	}

	key := podKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.pods[key]
	if !ok {
		return nil, objectNotFound("", resourcePods, name)
	}

	if err := enforcePodNodeNameImmutable(cur, &in); err != nil {
		return nil, err
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForLocked(req)
	in.TypeMeta = cur.TypeMeta
	// deletionTimestamp is server-owned, so preserve it across a PUT.
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds
	// A plain PUT takes/shares ownership: preserve prior managedFields and record
	// an Update entry for this fieldManager covering the fields it set.
	in.ManagedFields = upsertTypedUpdateEntry(cur.ManagedFields, updateManager(&req.Options),
		ownedLeaves(objectMap(&in)), apiVersionV1, s.now())

	if err := newFinalizersError("", "Pod", cur, &in); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy()}, nil
	}

	// Last finalizer removed on a Terminating Pod → complete the delete.
	if finalizersDrained(&in.ObjectMeta) {
		delete(s.pods, key)
		s.releaseQuotaLocked(namespace, "Pod", resourcePods)
		s.resyncEndpointsForNamespaceLocked(namespace)
		s.wPods.publish(EventDeleted, namespace, *in.DeepCopy())
		s.syncPodOwnerLocked(&in)

		return &Result{Object: in.DeepCopy()}, nil
	}

	pod := in
	// A spec-only PUT (no status) must not drop the Pod out of Running, so keep it
	// materialized like createPod does.
	if pod.Status.Phase == "" {
		s.markPodRunningLocked(&pod)
	}

	s.pods[key] = &pod
	// A new phase or spec can change whether a quota counts this Pod.
	s.releaseQuotaLocked(namespace, kindPod, resourcePods)
	// Labels may have changed to (no longer) match a Service selector.
	s.resyncEndpointsForNamespaceLocked(namespace)
	s.wPods.publish(EventModified, namespace, *pod.DeepCopy())

	return &Result{Object: pod.DeepCopy()}, nil
}

// enforcePodNodeNameImmutable applies kubernetes spec.nodeName immutability on a
// Pod replace. An empty incoming nodeName carries the stored binding forward (a
// spec-only PUT must not unschedule an already-bound Pod); a non-empty change to
// a bound Pod is rejected with 422 Invalid, matching the real apiserver.
func enforcePodNodeNameImmutable(cur, in *corev1.Pod) error {
	if cur.Spec.NodeName == "" || in.Spec.NodeName == cur.Spec.NodeName {
		return nil
	}

	if in.Spec.NodeName == "" {
		in.Spec.NodeName = cur.Spec.NodeName

		return nil
	}

	return invalid(kindPod, in.Name,
		fmt.Sprintf("Pod %q is invalid: spec.nodeName: Forbidden: field is immutable", in.Name),
		[]Cause{{
			Type:    causeTypeFieldValueForbidden,
			Message: "field is immutable",
			Field:   "spec.nodeName",
		}})
}

// Patch flow is identical across namespaced resources; sharing would force a
// runtime type-switch and obscure the resource-specific store access.
func (s *ClusterState) patchPod(req *Request, namespace, name string) (*Result, error) {
	key := podKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	isApply := req.PatchType == contentTypeApplyPatch

	cur, ok := s.pods[key]
	if !ok {
		return s.patchMissingPodLocked(req, namespace, name)
	}

	patched, err := applyOrPatch(s, req, apiVersionV1, cur)
	if err != nil {
		return nil, err
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if err := updateMismatch(patched.Name, patched.Namespace, name, namespace); err != nil {
		return nil, err
	}

	// spec.nodeName is immutable once bound, for patches as for PUT.
	if err := enforcePodNodeNameImmutable(cur, patched); err != nil {
		return nil, err
	}

	patched.ResourceVersion = s.rvForLocked(req)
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
		patched.ManagedFields = upsertTypedUpdateEntry(cur.ManagedFields, updateManager(&req.Options),
			changedLeaves(objectMap(cur), objectMap(patched)), apiVersionV1, s.now())
	}

	if err := newFinalizersError("", "Pod", cur, patched); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: patched.DeepCopy()}, nil
	}

	// A patch removing the last finalizer from a Terminating Pod completes the
	// delete (patch inherits cur's deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.pods, key)
		s.releaseQuotaLocked(namespace, "Pod", resourcePods)
		s.resyncEndpointsForNamespaceLocked(namespace)
		s.wPods.publish(EventDeleted, namespace, *patched.DeepCopy())
		s.syncPodOwnerLocked(patched)

		return &Result{Object: patched.DeepCopy()}, nil
	}

	s.pods[key] = patched
	// A new phase or spec can change whether a quota counts this Pod.
	s.releaseQuotaLocked(namespace, kindPod, resourcePods)
	// A patch may have changed labels that match a Service selector.
	s.resyncEndpointsForNamespaceLocked(namespace)
	s.wPods.publish(EventModified, namespace, *patched.DeepCopy())

	return &Result{Object: patched.DeepCopy()}, nil
}

// patchMissingPodLocked answers a patch of a Pod that does not exist: a
// server-side apply creates it, as upstream SSA does, and any other patch is
// a 404. Callers hold s.mu.
func (s *ClusterState) patchMissingPodLocked(req *Request, namespace, name string) (*Result, error) {
	if req.PatchType != contentTypeApplyPatch {
		return nil, objectNotFound("", resourcePods, name)
	}

	in, err := applyTypedObject(s, req, apiVersionV1,
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
	if err != nil {
		return nil, err
	}

	in.Name = name

	return s.createPodLocked(req, namespace, in)
}

func (s *ClusterState) deletePod(req *Request, namespace, name string) (*Result, error) {
	key := podKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	pod, ok := s.pods[key]
	if !ok {
		return nil, objectNotFound("", resourcePods, name)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, "Pod", pod); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: pod.DeepCopy()}, nil
	}

	s.deletePodRequestLocked(&req.Options.Delete, pod)

	return &Result{Object: pod.DeepCopy()}, nil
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
}

func podKey(namespace, name string) string {
	return namespace + "/" + name
}

// doPodSubresource serves the pod subresources kubectl reaches for. `log`
// returns synthetic container output (there are no real containers, but a
// clean 200 with a deterministic line keeps `kubectl logs` and log-scraping
// clients working). `eviction` deletes the Pod within its disruption budget.
// The streaming ones need a connection upgrade: serve answers exec and attach
// with a synthetic session, and portforward gets a typed 501 Status
// (deferred) so client-go surfaces a clear error rather than a raw
// connection failure.
func (s *ClusterState) doPodSubresource(req *Request) (*Result, error) {
	s.mu.RLock()
	pod, ok := s.pods[podKey(req.Namespace, req.Name)]

	var container string
	if ok {
		container = firstContainerName(pod)
	}
	s.mu.RUnlock()

	if !ok {
		return nil, objectNotFound("", resourcePods, req.Name)
	}

	switch req.Subresource {
	case subresourcePodLog:
		return podLog(req, container)
	case subresourcePodExec, subresourcePodAttach:
		// A client that can stream gets its session from Exec. Only a client
		// without a WebSocket (SPDY-only) or a delete is a plain request.
		return nil, badRequest("pods/" + req.Subresource +
			" requires a WebSocket streaming upgrade (v5.channel.k8s.io); the SPDY protocol is not supported")
	case subresourcePodPortForward:
		return nil, cerrors.NewReason(cerrors.Unimplemented, reasonNotImplemented,
			"pods/"+req.Subresource+" requires a streaming connection upgrade cloudemu does not implement")
	case subresourceEviction:
		return s.evictPod(req)
	default:
		return nil, notFound("subresource not implemented: pods/" + req.Name + "/" + req.Subresource)
	}
}

// reasonNotImplemented is the Status reason of a subresource cloudemu does not
// serve.
const reasonNotImplemented = "NotImplemented"

// podLog answers a deterministic synthetic log line for the requested
// container. Streaming options (follow, tail, previous) are accepted and
// ignored; the answer is a single flush, which kubectl handles fine.
func podLog(req *Request, defaultContainer string) (*Result, error) {
	if !req.reads() {
		return nil, methodNotAllowed("pods/log: method not allowed: " + req.method())
	}

	container := req.Options.Container
	if container == "" {
		container = defaultContainer
	}

	return &Result{Object: fmt.Sprintf("cloudemu: synthetic log stream for pod %s/%s container %q\n",
		req.Namespace, req.Name, container)}, nil
}

func firstContainerName(pod *corev1.Pod) string {
	if len(pod.Spec.Containers) > 0 {
		return pod.Spec.Containers[0].Name
	}

	return ""
}
