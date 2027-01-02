package kubernetes

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation/field"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	firstNodePort int32 = 30000
	lastNodePort  int32 = 32767
	// Kubernetes hands out automatic ports from here up and keeps the band
	// below for chosen ones, until the upper band is full.
	firstAutoNodePort int32 = 30086
)

// prepareServicePortsLocked computes the allocation from the live cluster.
// No reservation outlives a rejected write, dry run or deleted Service.
func (s *ClusterState) prepareServicePortsLocked(svc, old *corev1.Service) error {
	if err := servicePortsError(svc); err != nil {
		return err
	}

	needsPorts := svc.Spec.Type == corev1.ServiceTypeNodePort || svc.Spec.Type == corev1.ServiceTypeLoadBalancer

	defaultServicePorts(svc, old, needsPorts)

	var used map[int32]bool
	if needsPorts {
		used = s.occupiedNodePorts(old)
	}

	if err := reserveHealthCheck(svc, old, used); err != nil {
		return err
	}

	if !needsPorts {
		return rejectNodePorts(svc)
	}

	claimed := map[nodePortKey]bool{}
	if err := reserveNodePorts(svc, heldNodePorts(old), used, claimed); err != nil {
		return err
	}

	allocate := svc.Spec.AllocateLoadBalancerNodePorts
	if svc.Spec.Type == corev1.ServiceTypeLoadBalancer && allocate != nil && !*allocate {
		return nil
	}

	retainNodePorts(svc, old, claimed)

	// Only a Service that gets node ports for the first time shares one number
	// between protocols. A port added later gets its own.
	return assignNodePorts(svc, used, claimed, len(heldNodePorts(old)) == 0)
}

// heldNodePorts are the node ports of the stored Service. An update keeps them
// without a new check, so a restored Service stays writable.
func heldNodePorts(old *corev1.Service) map[int32]bool {
	held := map[int32]bool{}

	if old == nil {
		return held
	}

	for i := range old.Spec.Ports {
		if n := old.Spec.Ports[i].NodePort; n != 0 {
			held[n] = true
		}
	}

	return held
}

func defaultServicePorts(svc, old *corev1.Service, needsPorts bool) {
	inherited := map[int32]bool{}

	if !needsPorts && old != nil {
		for i := range old.Spec.Ports {
			inherited[old.Spec.Ports[i].NodePort] = true
		}
	}

	for i := range svc.Spec.Ports {
		port := &svc.Spec.Ports[i]
		if port.TargetPort == (intstr.IntOrString{}) {
			port.TargetPort = intstr.FromInt32(port.Port)
		}

		if inherited[port.NodePort] {
			port.NodePort = 0
		}
	}
}

func (s *ClusterState) occupiedNodePorts(old *corev1.Service) map[int32]bool {
	used := map[int32]bool{}

	for _, other := range s.services {
		if other == old {
			continue
		}

		for i := range other.Spec.Ports {
			used[other.Spec.Ports[i].NodePort] = true
		}

		if usesHealthCheck(other) && other.Spec.HealthCheckNodePort != 0 {
			used[other.Spec.HealthCheckNodePort] = true
		}
	}

	return used
}

func previousNodePort(old *corev1.Service, port *corev1.ServicePort) int32 {
	if old == nil {
		return 0
	}

	for i := range old.Spec.Ports {
		prev := &old.Spec.Ports[i]
		if prev.Name == port.Name {
			return prev.NodePort
		}
	}

	return 0
}

func rejectNodePorts(svc *corev1.Service) error {
	for i := range svc.Spec.Ports {
		if svc.Spec.Ports[i].NodePort != 0 {
			path := field.NewPath("spec", "ports").Index(i).Child("nodePort")
			return nodePortError(svc, field.Forbidden(path, "may not be used when type is '"+string(svc.Spec.Type)+"'"))
		}
	}

	return nil
}

// Cluster reservations are numeric. Within one Service, different protocols
// may share a number, as in a DNS Service with both TCP and UDP listeners.
type nodePortKey struct {
	number   int32
	protocol corev1.Protocol
}

func portKey(n int32, p corev1.Protocol) nodePortKey {
	if p == "" {
		p = corev1.ProtocolTCP
	}

	return nodePortKey{n, p}
}

func reserveNodePorts(svc *corev1.Service, held, used map[int32]bool, claimed map[nodePortKey]bool) error {
	path := field.NewPath("spec", "ports")

	for i := range svc.Spec.Ports {
		port := &svc.Spec.Ports[i]
		n := port.NodePort

		if n == 0 {
			continue
		}

		p := path.Index(i).Child("nodePort")
		key := portKey(n, port.Protocol)

		switch {
		case !held[n] && (n < firstNodePort || n > lastNodePort):
			msg := fmt.Sprintf("provided port is not in the valid range. The range of valid ports is %d-%d", firstNodePort, lastNodePort)
			return nodePortError(svc, field.Invalid(p, n, msg))
		case !held[n] && used[n]:
			return nodePortError(svc, field.Invalid(p, n, "provided port is already allocated"))
		case claimed[key]:
			return nodePortError(svc, field.Duplicate(p, n))
		}

		claimed[key] = true
	}

	return nil
}

func retainNodePorts(svc, old *corev1.Service, claimed map[nodePortKey]bool) {
	for i := range svc.Spec.Ports {
		port := &svc.Spec.Ports[i]
		n := previousNodePort(old, port)
		key := portKey(n, port.Protocol)

		if port.NodePort == 0 && n != 0 && !claimed[key] {
			port.NodePort = n
			claimed[key] = true
		}
	}
}

func assignNodePorts(svc *corev1.Service, used map[int32]bool, claimed map[nodePortKey]bool, share bool) error {
	shared := map[int32]int32{}

	for i := range svc.Spec.Ports {
		port := &svc.Spec.Ports[i]
		if port.NodePort != 0 {
			used[port.NodePort] = true
			shared[port.Port] = port.NodePort
		}
	}

	for i := range svc.Spec.Ports {
		port := &svc.Spec.Ports[i]
		if port.NodePort != 0 {
			continue
		}

		n := shared[port.Port]
		if !share || n == 0 || claimed[portKey(n, port.Protocol)] {
			var ok bool
			if n, ok = freeNodePort(used); !ok {
				return nodePortExhausted()
			}

			used[n] = true
			shared[port.Port] = n
		}

		port.NodePort = n
		claimed[portKey(n, port.Protocol)] = true
	}

	return nil
}

// freeNodePort searches the automatic band first, then the chosen one.
func freeNodePort(used map[int32]bool) (int32, bool) {
	const size = lastNodePort - firstNodePort + 1

	for i := range size {
		n := firstNodePort + (firstAutoNodePort-firstNodePort+i)%size
		if !used[n] {
			return n, true
		}
	}

	return 0, false
}

func nodePortExhausted() error {
	const msg = "failed to allocate a nodePort: the port range is full"

	return cerrors.New(cerrors.Internal, msg).WithDetails(&metav1.Status{
		Status: metav1.StatusFailure, Reason: metav1.StatusReasonInternalError, Code: statusInternalError, Message: msg,
	})
}

func nodePortError(svc *corev1.Service, e *field.Error) error {
	cause := Cause{Type: metav1.CauseType(e.Type), Field: e.Field, Message: e.ErrorBody()}
	return invalid(kindService, svc.Name, fmt.Sprintf("Service %q is invalid: %v", svc.Name, e), []Cause{cause})
}

func usesHealthCheck(svc *corev1.Service) bool {
	return svc.Spec.Type == corev1.ServiceTypeLoadBalancer && svc.Spec.ExternalTrafficPolicy == corev1.ServiceExternalTrafficPolicyLocal
}

func reserveHealthCheck(svc, old *corev1.Service, used map[int32]bool) error {
	n := svc.Spec.HealthCheckNodePort
	if n == 0 {
		return nil
	}

	path := field.NewPath("spec", "healthCheckNodePort")

	if !usesHealthCheck(svc) {
		if old != nil && usesHealthCheck(old) && old.Spec.HealthCheckNodePort == n {
			svc.Spec.HealthCheckNodePort = 0

			return nil
		}

		return nodePortError(svc, field.Forbidden(path, "requires a LoadBalancer with externalTrafficPolicy Local"))
	}

	if old != nil && usesHealthCheck(old) && old.Spec.HealthCheckNodePort == n {
		used[n] = true

		return nil
	}

	if n < firstNodePort || n > lastNodePort {
		return nodePortError(svc, field.Invalid(path, n, "health check port is outside the node port range"))
	}

	if used[n] {
		return nodePortError(svc, field.Invalid(path, n, "health check port is already allocated"))
	}

	used[n] = true

	return nil
}
