package kubernetes

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

const (
	firstNodePort int32 = 30000
	lastNodePort  int32 = 32767
)

// prepareServicePortsLocked computes the allocation from the live cluster.
// No reservation outlives a rejected write, dry run or deleted Service.
func (s *ClusterState) prepareServicePortsLocked(svc, old *corev1.Service) error {
	if err := servicePortsError(svc); err != nil {
		return err
	}

	needsPorts := svc.Spec.Type == corev1.ServiceTypeNodePort || svc.Spec.Type == corev1.ServiceTypeLoadBalancer

	defaultServicePorts(svc, old, needsPorts)

	if !needsPorts {
		return reserveNodePorts(svc, nil, false)
	}

	used := s.occupiedNodePorts(old)
	if svc.Spec.HealthCheckNodePort != 0 {
		used[svc.Spec.HealthCheckNodePort] = true
	}

	if err := reserveNodePorts(svc, used, true); err != nil {
		return err
	}

	retainNodePorts(svc, old, used)

	return assignNodePorts(svc, used)
}

func defaultServicePorts(svc, old *corev1.Service, needsPorts bool) {
	for i := range svc.Spec.Ports {
		port := &svc.Spec.Ports[i]
		if port.TargetPort == (intstr.IntOrString{}) {
			port.TargetPort = intstr.FromInt32(port.Port)
		}

		if !needsPorts && old != nil && port.NodePort == previousNodePort(old, port) {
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

		if other.Spec.HealthCheckNodePort != 0 {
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

// Reserve explicit ports first so an earlier automatic port cannot take one.
func reserveNodePorts(svc *corev1.Service, used map[int32]bool, allowed bool) error {
	path := field.NewPath("spec", "ports")

	for i := range svc.Spec.Ports {
		n := svc.Spec.Ports[i].NodePort
		if n == 0 {
			continue
		}

		p := path.Index(i).Child("nodePort")

		switch {
		case !allowed:
			return nodePortError(svc, field.Forbidden(p, "may not be used when type is '"+string(svc.Spec.Type)+"'"))
		case n < firstNodePort || n > lastNodePort:
			msg := fmt.Sprintf("provided port is not in the valid range. The range of valid ports is %d-%d", firstNodePort, lastNodePort)
			return nodePortError(svc, field.Invalid(p, n, msg))
		case used[n]:
			return nodePortError(svc, field.Invalid(p, n, "provided port is already allocated"))
		}

		used[n] = true
	}

	return nil
}

func retainNodePorts(svc, old *corev1.Service, used map[int32]bool) {
	// Retain existing allocations before assigning ports to new entries.
	for i := range svc.Spec.Ports {
		port := &svc.Spec.Ports[i]
		if n := previousNodePort(old, port); port.NodePort == 0 && n != 0 && !used[n] {
			port.NodePort = n
			used[n] = true
		}
	}
}

func assignNodePorts(svc *corev1.Service, used map[int32]bool) error {
	allocate := svc.Spec.AllocateLoadBalancerNodePorts
	if svc.Spec.Type == corev1.ServiceTypeLoadBalancer && allocate != nil && !*allocate {
		return nil
	}

	next := firstNodePort

	for i := range svc.Spec.Ports {
		port := &svc.Spec.Ports[i]
		if port.NodePort != 0 {
			continue
		}

		for next <= lastNodePort && used[next] {
			next++
		}

		if next > lastNodePort {
			p := field.NewPath("spec", "ports").Index(i).Child("nodePort")
			return nodePortError(svc, field.Invalid(p, port.NodePort, "the port range is full"))
		}

		port.NodePort = next
		next++
	}

	return nil
}

func nodePortError(svc *corev1.Service, e *field.Error) error {
	cause := Cause{Type: metav1.CauseType(e.Type), Field: e.Field, Message: e.ErrorBody()}
	return invalid(kindService, svc.Name, fmt.Sprintf("Service %q is invalid: %v", svc.Name, e), []Cause{cause})
}
