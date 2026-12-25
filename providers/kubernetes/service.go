package kubernetes

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// clusterIPNone is the sentinel value a client sets on a headless Service;
// real apiserver leaves the ClusterIP empty in that case.
const clusterIPNone = "None"

// serveServices dispatches /api/v1/{namespaces/{ns}/services|services}
// requests.
//
// Per-resource files share the dispatch shape on purpose; each resource keeps
// its quirks (Service ClusterIP, Secret StringData merge) close to its type.
//
//nolint:dupl // see comment above.
func (s *ClusterState) serveServices(w http.ResponseWriter, r *http.Request, route *Route) {
	if route.APIGroup != "" || route.APIVersion != apiVersionV1 {
		k8sstatus.WriteNotFound(w, "k8s api: services are only served at /api/v1")

		return
	}

	if route.Namespace == "" {
		if r.Method != http.MethodGet {
			k8sstatus.WriteMethodNotAllowed(w, "k8s api: services cluster-wide: method not allowed: "+r.Method)

			return
		}

		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchServices(w, r, "")

			return
		}

		s.listServicesAllNamespaces(w, r)

		return
	}

	if !s.namespaceExists(route.Namespace) {
		k8sstatus.WriteNotFound(w, "k8s api: namespace not found: "+route.Namespace)

		return
	}

	if route.Name == "" {
		s.serveServiceCollection(w, r, route.Namespace)

		return
	}

	s.serveServiceItem(w, r, route.Namespace, route.Name)
}

func (s *ClusterState) serveServiceCollection(w http.ResponseWriter, r *http.Request, namespace string) {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("watch") == watchQueryValue {
			s.watchServices(w, r, namespace)

			return
		}

		s.listServices(w, r, namespace)
	case http.MethodPost:
		s.createService(w, r, namespace)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: services collection: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) watchServices(w http.ResponseWriter, r *http.Request, namespace string) {
	serveWatch(s, w, r, s.wServices, namespace, "v1", "Service",
		func() []corev1.Service { return s.collectServicesLocked(namespace) })
}

func (s *ClusterState) serveServiceItem(w http.ResponseWriter, r *http.Request, namespace, name string) {
	switch r.Method {
	case http.MethodGet:
		s.getService(w, r, namespace, name)
	case http.MethodPut:
		s.updateService(w, r, namespace, name)
	case http.MethodPatch:
		s.patchService(w, r, namespace, name)
	case http.MethodDelete:
		s.deleteService(w, r, namespace, name)
	default:
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: service item: method not allowed: "+r.Method)
	}
}

func (s *ClusterState) createService(w http.ResponseWriter, r *http.Request, namespace string) {
	var in corev1.Service
	if !readJSON(w, r, &in) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.createServiceLocked(w, r, namespace, &in)
}

// createServiceLocked persists a new Service (ClusterIP allocation + paired
// Endpoints). The caller holds s.mu. Shared by POST create and apply-create.
func (s *ClusterState) createServiceLocked(w http.ResponseWriter, r *http.Request, namespace string, in *corev1.Service) {
	if in.Name == "" {
		k8sstatus.WriteBadRequest(w, "k8s api: service: metadata.name is required")

		return
	}

	if rejectURLMismatch(w, "", in.Namespace, "", namespace) {
		return
	}

	in.Namespace = namespace

	key := serviceKey(namespace, in.Name)

	if _, ok := s.services[key]; ok {
		k8sstatus.WriteAlreadyExists(w, "k8s api: service already exists: "+key)

		return
	}

	s.stamp(&in.ObjectMeta, r)
	in.TypeMeta = metav1.TypeMeta{Kind: "Service", APIVersion: "v1"}

	if in.Spec.Type == "" {
		in.Spec.Type = corev1.ServiceTypeClusterIP
	}

	// ClusterIP allocation. "" → allocate next sequential IP. "None" →
	// headless: keep as-is and leave ClusterIPs nil. Anything else → accept
	// verbatim (real apiserver validates conflicts; a test backend doesn't
	// need to).
	if in.Spec.ClusterIP == "" {
		in.Spec.ClusterIP = s.allocateClusterIPLocked()
	}

	if len(in.Spec.ClusterIPs) == 0 && in.Spec.ClusterIP != "" && in.Spec.ClusterIP != clusterIPNone {
		in.Spec.ClusterIPs = []string{in.Spec.ClusterIP}
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusCreated, in)

		return
	}

	svc := *in
	s.services[key] = &svc

	// Auto-create the Endpoints object, then let the endpoints controller fill
	// its Subsets from Running Pods that match the Service selector.
	ep := s.newEndpointsObject(namespace, svc.Name)
	s.endpoints[endpointsKey(namespace, svc.Name)] = ep

	s.wServices.publish(EventAdded, namespace, *svc.DeepCopy())
	s.wEndpoints.publish(EventAdded, namespace, *ep.DeepCopy())
	s.reconcileServiceEndpointsLocked(&svc)

	k8sstatus.WriteJSON(w, http.StatusCreated, &svc)
}

func (s *ClusterState) listServices(w http.ResponseWriter, r *http.Request, namespace string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectServicesLocked(namespace), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.ServiceList{
		TypeMeta: metav1.TypeMeta{Kind: "ServiceList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) listServicesAllNamespaces(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, ok := listPage(s, s.collectServicesLocked(""), w, r)
	if !ok {
		return
	}

	s.writeList(w, r, &corev1.ServiceList{
		TypeMeta: metav1.TypeMeta{Kind: "ServiceList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	})
}

func (s *ClusterState) collectServicesLocked(namespace string) []corev1.Service {
	keys := make([]string, 0, len(s.services))

	for k := range s.services {
		if namespace == "" || strings.HasPrefix(k, namespace+"/") {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	items := make([]corev1.Service, 0, len(keys))
	for _, k := range keys {
		items = append(items, *s.services[k].DeepCopy())
	}

	return items
}

func (s *ClusterState) getService(w http.ResponseWriter, r *http.Request, namespace, name string) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	svc, ok := s.services[serviceKey(namespace, name)]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: service not found: "+namespace+"/"+name)

		return
	}

	s.writeObject(w, r, svc.DeepCopy())
}

func (s *ClusterState) updateService(w http.ResponseWriter, r *http.Request, namespace, name string) {
	var in corev1.Service
	if !readJSON(w, r, &in) {
		return
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if rejectUpdateMismatch(w, in.Name, in.Namespace, name, namespace) {
		return
	}

	key := serviceKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.services[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: service not found: "+key)

		return
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForRequestLocked(r)
	in.TypeMeta = cur.TypeMeta
	in.DeletionTimestamp, in.DeletionGracePeriodSeconds = cur.DeletionTimestamp, cur.DeletionGracePeriodSeconds

	// ClusterIP is immutable after Create (kubernetes apiserver semantics).
	// Carry the allocated IP forward regardless of what the client sends.
	in.Spec.ClusterIP = cur.Spec.ClusterIP
	in.Spec.ClusterIPs = cur.Spec.ClusterIPs

	// Real apiserver requires .spec.type to remain set after the first
	// successful create. If the client omits it, fall back to the stored
	// value rather than silently corrupting the object.
	if in.Spec.Type == "" {
		in.Spec.Type = cur.Spec.Type
	}

	if rejectNewFinalizers(w, "", "Service", cur, &in) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, &in)

		return
	}

	svc := in
	if finalizersDrained(&svc.ObjectMeta) {
		delete(s.services, key)
		s.serviceRemoved(&svc)
		s.wServices.publish(EventDeleted, namespace, *svc.DeepCopy())
	} else {
		s.services[key] = &svc
		s.wServices.publish(EventModified, namespace, *svc.DeepCopy())
	}

	k8sstatus.WriteJSON(w, http.StatusOK, &svc)
}

func (s *ClusterState) patchService(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := serviceKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.services[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if r.Header.Get("Content-Type") == contentTypeApplyPatch {
			in, aok := serverSideApplyTyped(s, w, r, apiVersionV1,
				&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if !aok {
				return
			}

			in.Name = name
			s.createServiceLocked(w, r, namespace, in)

			return
		}

		k8sstatus.WriteNotFound(w, "k8s api: service not found: "+key)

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

	patched.ResourceVersion = s.rvForRequestLocked(r)
	// Same ClusterIP-immutable rule as updateService.
	patched.Spec.ClusterIP = cur.Spec.ClusterIP
	patched.Spec.ClusterIPs = cur.Spec.ClusterIPs

	if rejectNewFinalizers(w, "", "Service", cur, patched) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	// A patch that drops the last finalizer from a Terminating object completes
	// the delete (the patch was merged onto cur, so it inherits deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.services, key)
		s.wServices.publish(EventDeleted, namespace, *patched.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, patched)

		return
	}

	s.services[key] = patched
	s.wServices.publish(EventModified, namespace, *patched.DeepCopy())
	k8sstatus.WriteJSON(w, http.StatusOK, patched)
}

func (s *ClusterState) deleteService(w http.ResponseWriter, r *http.Request, namespace, name string) {
	key := serviceKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	svc, ok := s.services[key]
	if !ok {
		k8sstatus.WriteNotFound(w, "k8s api: service not found: "+key)

		return
	}

	if !checkPreconditions(w, r, "Service", svc) {
		return
	}

	if isDryRun(r) {
		k8sstatus.WriteJSON(w, http.StatusOK, svc.DeepCopy())

		return
	}

	// Finalizer-gated deletion: a Service with finalizers goes Terminating and is
	// removed only when the last finalizer is dropped via update/patch.
	s.applyPropagationLocked(r, "", "Service", svc)

	if s.markForDeletion(&svc.ObjectMeta) {
		svc.ResourceVersion = s.nextClusterRVLocked()
		s.wServices.publish(EventModified, namespace, *svc.DeepCopy())
		k8sstatus.WriteJSON(w, http.StatusOK, svc.DeepCopy())

		return
	}

	delete(s.services, key)
	s.wServices.publish(EventDeleted, namespace, *svc.DeepCopy())

	// Tear down the paired Endpoints object so Watch subscribers see it go
	// away alongside the Service.
	if ep, ok := s.endpoints[endpointsKey(namespace, name)]; ok {
		delete(s.endpoints, endpointsKey(namespace, name))
		s.wEndpoints.publish(EventDeleted, namespace, *ep.DeepCopy())
	}

	k8sstatus.WriteJSON(w, http.StatusOK, svc.DeepCopy())
}

func serviceKey(namespace, name string) string {
	return namespace + "/" + name
}

// allocateClusterIPLocked hands out the next sequential ClusterIP from
// 10.96.0.0/12. Caller must hold s.mu (write lock).
//
// Real apiserver allocates from a per-cluster CIDR bitmap and reclaims IPs
// on Service deletion. Tests don't typically reuse IPs, so we use a simple
// monotonic counter that never reclaims; the 10.96.0.0/12 range gives us
// over a million IPs before wrap-around, which is more than enough.
func (s *ClusterState) allocateClusterIPLocked() string {
	offset := s.nextClusterIP
	s.nextClusterIP++

	// 10.96.0.0 + offset rendered as a dotted-quad. Only the lower 20 bits
	// are interesting for a /12; mask just in case to avoid garbage values
	// in the unlikely event of overflow.
	const (
		baseAddr        uint32 = 10<<24 | 96<<16
		octetMask       uint32 = 0xFF
		serviceCIDRMask uint32 = 0x000FFFFF // /12: host bits below the network
		shift1                 = 24
		shift2                 = 16
		shift3                 = 8
	)

	addr := baseAddr + (offset & serviceCIDRMask)

	return fmt.Sprintf("%d.%d.%d.%d",
		(addr>>shift1)&octetMask,
		(addr>>shift2)&octetMask,
		(addr>>shift3)&octetMask,
		addr&octetMask,
	)
}
