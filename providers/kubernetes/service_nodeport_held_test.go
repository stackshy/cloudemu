package kubernetes

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A snapshot from an older build can hold a shared or out-of-range node port.
// An update that keeps those numbers must still be accepted.
func TestNodePortsHeldByRestoredServiceAreNotRechecked(t *testing.T) {
	stored := func(name string, ports ...int32) *corev1.Service {
		svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort}}
		for _, n := range ports {
			svc.Spec.Ports = append(svc.Spec.Ports, corev1.ServicePort{Name: fmt.Sprintf("p%d", n), Port: n, NodePort: n})
		}

		return svc
	}
	old := stored("a", 30001, 80)
	s := &ClusterState{services: map[string]*corev1.Service{"default/a": old, "default/b": stored("b", 30001)}}

	require.NoError(t, s.prepareServicePortsLocked(old.DeepCopy(), old))

	changed := old.DeepCopy()
	changed.Spec.Ports[1].NodePort = 81
	require.Error(t, s.prepareServicePortsLocked(changed, old))
}
