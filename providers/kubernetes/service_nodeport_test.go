package kubernetes_test

import (
	"net/http"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestServiceNodePortAllocation(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)
	path := base + "/api/v1/namespaces/default/services"
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort,
		Ports: []corev1.ServicePort{{Name: "http", Port: 80}, {Name: "https", Port: 443, NodePort: 30000}}}}
	var created corev1.Service
	mustDecode(t, do(t, http.MethodPost, path, mustJSON(t, svc)).Body, &created)
	ports := created.Spec.Ports
	if len(ports) != 2 || ports[0].NodePort <= 30000 || ports[0].NodePort > 32767 ||
		ports[1].NodePort != 30000 || ports[0].TargetPort.IntVal != 80 {
		t.Fatalf("allocated ports: %+v", ports)
	}
	svc.Spec.Ports[1].NodePort = 0
	svc.Spec.Ports[0], svc.Spec.Ports[1] = svc.Spec.Ports[1], svc.Spec.Ports[0]
	var updated corev1.Service
	mustDecode(t, do(t, http.MethodPut, path+"/web", mustJSON(t, svc)).Body, &updated)
	if updated.Spec.Ports[0].NodePort != 30000 || updated.Spec.Ports[1].NodePort != ports[0].NodePort {
		t.Fatalf("reordered: %+v", updated.Spec.Ports)
	}
	wantStatus(t, mergePatch(t, path+"/web", `{"spec":{"ports":[{"name":"secure","port":443,"nodePort":32768}]}}`),
		http.StatusUnprocessableEntity)
	svc.Name = "other"
	svc.Spec.Ports = svc.Spec.Ports[:1]
	for _, port := range []int32{29999, 32768, 30000, ports[0].NodePort} {
		svc.Spec.Ports[0].NodePort = port
		resp := do(t, http.MethodPost, path, mustJSON(t, svc))
		var status metav1.Status
		mustDecode(t, resp.Body, &status)
		if resp.StatusCode != http.StatusUnprocessableEntity || status.Reason != metav1.StatusReasonInvalid ||
			status.Details == nil || len(status.Details.Causes) == 0 || status.Details.Causes[0].Field != "spec.ports[0].nodePort" {
			t.Fatalf("port %d: %+v", port, status)
		}
	}
	wantStatus(t, mergePatch(t, path+"/web", `{"spec":{"type":"ClusterIP"}}`), http.StatusOK)
	svc.Spec.Ports[0].NodePort = 30000
	wantStatus(t, do(t, http.MethodPost, path+"?dryRun=All", mustJSON(t, svc)), http.StatusCreated)
	wantStatus(t, do(t, http.MethodPost, path, mustJSON(t, svc)), http.StatusCreated)
}

func TestServiceNodePortClusterScope(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)
	path := base + "/api/v1/namespaces/"
	body := []byte(`{"metadata":{"name":"web"},"spec":{"type":"NodePort","ports":[{"port":80,"nodePort":32767,"targetPort":"http"}]}}`)
	var created corev1.Service
	mustDecode(t, do(t, http.MethodPost, path+"default/services", body).Body, &created)
	if created.Spec.Ports[0].TargetPort.StrVal != "http" {
		t.Fatal("named target was overwritten")
	}
	wantStatus(t, do(t, http.MethodPost, path+"kube-system/services", body), http.StatusUnprocessableEntity)
	resp := do(t, http.MethodDelete, path+"default/services/web", nil)
	resp.Body.Close()
	wantStatus(t, do(t, http.MethodPost, path+"kube-system/services", body), http.StatusCreated)
}

func TestServiceNodePortTypes(t *testing.T) {
	base, cleanup := newFixture(t)
	t.Cleanup(cleanup)
	path := base + "/api/v1/namespaces/default/services"
	for _, tc := range []struct {
		name     string
		kind     corev1.ServiceType
		allocate bool
		want     bool
	}{
		{"cluster", corev1.ServiceTypeClusterIP, false, false},
		{"external", corev1.ServiceTypeLoadBalancer, true, true},
		{"direct", corev1.ServiceTypeLoadBalancer, false, false},
	} {
		svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: tc.name}, Spec: corev1.ServiceSpec{Type: tc.kind, Ports: []corev1.ServicePort{{Port: 80}}}}
		if !tc.allocate && tc.kind == corev1.ServiceTypeLoadBalancer {
			svc.Spec.AllocateLoadBalancerNodePorts = &tc.allocate
		}
		var got corev1.Service
		mustDecode(t, do(t, http.MethodPost, path, mustJSON(t, svc)).Body, &got)
		if (got.Spec.Ports[0].NodePort != 0) != tc.want || got.Spec.Ports[0].TargetPort.IntVal != 80 {
			t.Fatalf("%s: %+v", tc.name, got.Spec.Ports)
		}
	}
}
