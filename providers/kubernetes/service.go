package kubernetes

import (
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// clusterIPNone is the sentinel value a client sets on a headless Service;
// real apiserver leaves the ClusterIP empty in that case.
const clusterIPNone = "None"

// doServices serves /api/v1/{namespaces/{ns}/services|services}.
func (s *ClusterState) doServices(req *Request) (*Result, error) {
	return s.doNamespaced(req, &namespacedKind{
		plural: resourceServices, item: "service item",
		list: s.listServices, create: s.createService, get: s.getService,
		update: s.updateService, patch: s.patchService, del: s.deleteService,
	})
}

func (s *ClusterState) createService(req *Request, namespace string) (*Result, error) {
	var in corev1.Service
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.createServiceLocked(req, namespace, &in)
}

// createServiceLocked persists a new Service (ClusterIP allocation + paired
// Endpoints). The caller holds s.mu. Shared by POST create and apply-create.
func (s *ClusterState) createServiceLocked(req *Request, namespace string, in *corev1.Service) (*Result, error) {
	if in.Name == "" {
		return nil, badRequest("service: metadata.name is required")
	}

	if err := urlMismatch("", in.Namespace, "", namespace); err != nil {
		return nil, err
	}

	in.Namespace = namespace

	key := serviceKey(namespace, in.Name)

	if _, ok := s.services[key]; ok {
		return nil, objectAlreadyExists("", resourceServices, in.Name)
	}

	s.stamp(&in.ObjectMeta, req)
	in.TypeMeta = metav1.TypeMeta{Kind: "Service", APIVersion: "v1"}

	if in.Spec.Type == "" {
		in.Spec.Type = corev1.ServiceTypeClusterIP
	}

	if err := s.prepareServicePortsLocked(in, nil); err != nil {
		return nil, err
	}

	s.assignClusterIPLocked(in)

	if req.dryRun() {
		return &Result{Object: in.DeepCopy(), Created: true}, nil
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
	s.releaseQuotaLocked(namespace, kindEndpoints, resourceEndpoints)

	return &Result{Object: svc.DeepCopy(), Created: true}, nil
}

// assignClusterIPLocked gives a new Service its ClusterIP. "" → allocate next
// sequential IP. "None" → headless: keep as-is and leave ClusterIPs nil.
// Anything else → accept verbatim (real apiserver validates conflicts; a test
// backend doesn't need to).
func (s *ClusterState) assignClusterIPLocked(in *corev1.Service) {
	if in.Spec.ClusterIP == "" {
		in.Spec.ClusterIP = s.allocateClusterIPLocked()
	}

	if len(in.Spec.ClusterIPs) == 0 && in.Spec.ClusterIP != "" && in.Spec.ClusterIP != clusterIPNone {
		in.Spec.ClusterIPs = []string{in.Spec.ClusterIP}
	}
}

// servicePortsError refuses wrong ports with 422, as the apiserver does
// (ValidateService): a Service needs a port unless it is headless or an
// ExternalName, and with several ports each one needs its own name.
func servicePortsError(svc *corev1.Service) error {
	var errs field.ErrorList

	path := field.NewPath("spec", "ports")

	if len(svc.Spec.Ports) == 0 && svc.Spec.ClusterIP != clusterIPNone && svc.Spec.Type != corev1.ServiceTypeExternalName {
		errs = append(errs, field.Required(path, ""))
	}

	names := make(map[string]bool, len(svc.Spec.Ports))

	for i := range svc.Spec.Ports {
		errs = append(errs, servicePortErrors(&svc.Spec.Ports[i], len(svc.Spec.Ports) > 1, names, path.Index(i))...)
	}

	if len(errs) == 0 {
		return nil
	}

	causes := make([]Cause, 0, len(errs))
	for _, e := range errs {
		causes = append(causes, Cause{Type: metav1.CauseType(e.Type), Field: e.Field, Message: e.ErrorBody()})
	}

	return invalid(kindService, svc.Name, fmt.Sprintf("Service %q is invalid: %v", svc.Name, errs.ToAggregate()), causes)
}

// servicePortErrors checks one port. names holds the names of the ports before it.
func servicePortErrors(port *corev1.ServicePort, needsName bool, names map[string]bool, path *field.Path) field.ErrorList {
	var errs field.ErrorList

	switch {
	case port.Name == "" && needsName:
		errs = append(errs, field.Required(path.Child("name"), ""))
	case port.Name != "" && names[port.Name]:
		errs = append(errs, field.Duplicate(path.Child("name"), port.Name))
	}

	names[port.Name] = true

	for _, msg := range validation.IsValidPortNum(int(port.Port)) {
		errs = append(errs, field.Invalid(path.Child("port"), port.Port, msg))
	}

	return errs
}

func (s *ClusterState) listServices(req *Request, namespace string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, cont, err := typedPage(s, s.collectServicesLocked(namespace), req)
	if err != nil {
		return nil, err
	}

	return s.typedList(&corev1.ServiceList{
		TypeMeta: metav1.TypeMeta{Kind: "ServiceList", APIVersion: "v1"},
		ListMeta: metav1.ListMeta{Continue: cont},
		Items:    items,
	}), nil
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

func (s *ClusterState) getService(_ *Request, namespace, name string) (*Result, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	svc, ok := s.services[serviceKey(namespace, name)]
	if !ok {
		return nil, objectNotFound("", resourceServices, name)
	}

	return typedObject(svc.DeepCopy()), nil
}

func (s *ClusterState) updateService(req *Request, namespace, name string) (*Result, error) {
	var in corev1.Service
	if err := decodeObject(req.Body, &in); err != nil {
		return nil, err
	}

	// The body must carry exactly the URL's name, and a set namespace must
	// match (upstream checkName).
	if err := updateMismatch(in.Name, in.Namespace, name, namespace); err != nil {
		return nil, err
	}

	key := serviceKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.services[key]
	if !ok {
		return nil, objectNotFound("", resourceServices, name)
	}

	in.Namespace = namespace
	in.UID = cur.UID
	in.CreationTimestamp = cur.CreationTimestamp
	in.ResourceVersion = s.rvForLocked(req)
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

	if err := s.prepareServicePortsLocked(&in, cur); err != nil {
		return nil, err
	}

	if err := newFinalizersError("", "Service", cur, &in); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: in.DeepCopy()}, nil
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

	return &Result{Object: svc.DeepCopy()}, nil
}

func (s *ClusterState) patchService(req *Request, namespace, name string) (*Result, error) {
	key := serviceKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	cur, ok := s.services[key]
	if !ok {
		// Server-side apply to a missing object creates it (upstream SSA).
		if req.PatchType == contentTypeApplyPatch {
			in, err := applyTypedObject(s, req, apiVersionV1,
				&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}})
			if err != nil {
				return nil, err
			}

			in.Name = name

			return s.createServiceLocked(req, namespace, in)
		}

		return nil, objectNotFound("", resourceServices, name)
	}

	patched, err := applyOrPatch(s, req, apiVersionV1, cur)
	if err != nil {
		return nil, err
	}

	// A patch cannot rename the object or move it (upstream checkName).
	if err := updateMismatch(patched.Name, patched.Namespace, name, namespace); err != nil {
		return nil, err
	}

	patched.ResourceVersion = s.rvForLocked(req)
	// Same ClusterIP-immutable rule as updateService.
	patched.Spec.ClusterIP = cur.Spec.ClusterIP
	patched.Spec.ClusterIPs = cur.Spec.ClusterIPs

	if err := s.prepareServicePortsLocked(patched, cur); err != nil {
		return nil, err
	}

	if err := newFinalizersError("", "Service", cur, patched); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: patched.DeepCopy()}, nil
	}

	// A patch that drops the last finalizer from a Terminating object completes
	// the delete (the patch was merged onto cur, so it inherits deletionTimestamp).
	if finalizersDrained(&patched.ObjectMeta) {
		delete(s.services, key)
		s.wServices.publish(EventDeleted, namespace, *patched.DeepCopy())

		return &Result{Object: patched.DeepCopy()}, nil
	}

	s.services[key] = patched
	s.wServices.publish(EventModified, namespace, *patched.DeepCopy())

	return &Result{Object: patched.DeepCopy()}, nil
}

func (s *ClusterState) deleteService(req *Request, namespace, name string) (*Result, error) {
	key := serviceKey(namespace, name)

	s.mu.Lock()
	defer s.mu.Unlock()

	svc, ok := s.services[key]
	if !ok {
		return nil, objectNotFound("", resourceServices, name)
	}

	if err := preconditionsError(&req.Options.Delete, req.Group, "Service", svc); err != nil {
		return nil, err
	}

	if req.dryRun() {
		return &Result{Object: svc.DeepCopy()}, nil
	}

	// Finalizer-gated deletion: a Service with finalizers goes Terminating and is
	// removed only when the last finalizer is dropped via update/patch.
	s.propagateLocked(&req.Options.Delete, "", "Service", svc)

	if s.markForDeletion(&svc.ObjectMeta) {
		svc.ResourceVersion = s.nextClusterRVLocked()
		s.wServices.publish(EventModified, namespace, *svc.DeepCopy())

		return &Result{Object: svc.DeepCopy()}, nil
	}

	delete(s.services, key)
	s.wServices.publish(EventDeleted, namespace, *svc.DeepCopy())

	// Tear down the paired Endpoints object so Watch subscribers see it go
	// away alongside the Service.
	if ep, ok := s.endpoints[endpointsKey(namespace, name)]; ok {
		delete(s.endpoints, endpointsKey(namespace, name))
		s.wEndpoints.publish(EventDeleted, namespace, *ep.DeepCopy())
		s.releaseQuotaLocked(namespace, kindEndpoints, resourceEndpoints)
	}

	return &Result{Object: svc.DeepCopy()}, nil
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
