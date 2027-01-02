package kubernetes_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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
	conflict := do(t, http.MethodPost, path+"kube-system/services", body)
	var status metav1.Status
	mustDecode(t, conflict.Body, &status)
	require.Equal(t, http.StatusUnprocessableEntity, conflict.StatusCode)
	require.Equal(t, metav1.StatusReasonInvalid, status.Reason)
	require.NotNil(t, status.Details)
	require.Len(t, status.Details.Causes, 1)
	require.Equal(t, "spec.ports[0].nodePort", status.Details.Causes[0].Field)
	resp := do(t, http.MethodDelete, path+"default/services/web", nil)
	resp.Body.Close()
	var reused corev1.Service
	mustDecode(t, do(t, http.MethodPost, path+"kube-system/services", body).Body, &reused)
	require.Len(t, reused.Spec.Ports, 1)
	require.Equal(t, int32(32767), reused.Spec.Ports[0].NodePort)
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

func TestNodePortsClientGo(t *testing.T) {
	f := newDelFixture(t)
	ctx := t.Context()
	services := f.cs.CoreV1().Services("default")
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "dns"}, Spec: corev1.ServiceSpec{
		Type: corev1.ServiceTypeLoadBalancer,
		Ports: []corev1.ServicePort{
			{Name: "tcp", Port: 53, Protocol: corev1.ProtocolTCP},
			{Name: "udp", Port: 53, Protocol: corev1.ProtocolUDP, NodePort: 30053},
		},
	}}
	created, err := services.Create(ctx, svc, metav1.CreateOptions{})
	require.NoError(t, err)
	require.Len(t, created.Spec.Ports, 2)
	for i := range created.Spec.Ports {
		require.Equal(t, int32(30053), created.Spec.Ports[i].NodePort)
		created.Spec.Ports[i].NodePort = 0
	}

	updated, err := services.Update(ctx, created, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, int32(30053), updated.Spec.Ports[0].NodePort)
	require.Equal(t, int32(30053), updated.Spec.Ports[1].NodePort)

	_, err = services.Patch(ctx, "dns", types.MergePatchType, []byte(`{"spec":{"ports":[{"port":80,"nodePort":29999}]}}`), metav1.PatchOptions{})
	require.True(t, apierrors.IsInvalid(err), "patch: %v", err)
	cause, ok := apierrors.StatusCause(err, metav1.CauseTypeFieldValueInvalid)
	require.True(t, ok)
	require.Equal(t, "spec.ports[0].nodePort", cause.Field)

	optOut := false
	updated.Spec.AllocateLoadBalancerNodePorts = &optOut
	updated.Spec.Ports[0].NodePort = 0
	updated, err = services.Update(ctx, updated, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Zero(t, updated.Spec.Ports[0].NodePort)
	require.Equal(t, int32(30053), updated.Spec.Ports[1].NodePort)
	updated.Spec.Type = corev1.ServiceTypeClusterIP
	updated.Spec.AllocateLoadBalancerNodePorts = nil
	updated.Spec.Ports[1].Name = "renamed"
	updated, err = services.Update(ctx, updated, metav1.UpdateOptions{})
	require.NoError(t, err)
	stored, err := services.Get(ctx, "dns", metav1.GetOptions{})
	require.NoError(t, err)
	for _, result := range []*corev1.Service{updated, stored} {
		require.Len(t, result.Spec.Ports, 2)
		for _, port := range result.Spec.Ports {
			require.Zero(t, port.NodePort)
		}
	}
}

func TestNodePortsSharedAutomatic(t *testing.T) {
	f := newDelFixture(t)
	services := f.cs.CoreV1().Services("default")
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "dns"}, Spec: corev1.ServiceSpec{
		Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Name: "tcp", Port: 53}, {Name: "udp", Port: 53, Protocol: corev1.ProtocolUDP}},
	}}
	got, err := services.Create(t.Context(), svc, metav1.CreateOptions{})
	require.NoError(t, err)
	require.NotZero(t, got.Spec.Ports[0].NodePort)
	require.Equal(t, got.Spec.Ports[0].NodePort, got.Spec.Ports[1].NodePort)
	got.Spec.Ports[1].Protocol = corev1.ProtocolTCP
	_, err = services.Update(t.Context(), got, metav1.UpdateOptions{})
	require.True(t, apierrors.IsInvalid(err), "same protocol: %v", err)
}

func TestNodePortsAutomaticLeavesChosenBandFree(t *testing.T) {
	f := newDelFixture(t)
	services := f.cs.CoreV1().Services("default")
	create := func(name string, port int32) int32 {
		got, err := services.Create(t.Context(), &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Port: 80, NodePort: port}},
		}}, metav1.CreateOptions{})
		require.NoError(t, err)

		return got.Spec.Ports[0].NodePort
	}

	require.Equal(t, int32(30086), create("auto", 0))
	require.Equal(t, int32(30000), create("chosen", 30000))
}

func TestNodePortAddedOnUpdateIsNotShared(t *testing.T) {
	f := newDelFixture(t)
	services := f.cs.CoreV1().Services("default")
	got, err := services.Create(t.Context(), &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "dns"}, Spec: corev1.ServiceSpec{
		Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Name: "tcp", Port: 53}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)

	got.Spec.Ports = append(got.Spec.Ports, corev1.ServicePort{Name: "udp", Port: 53, Protocol: corev1.ProtocolUDP})
	updated, err := services.Update(t.Context(), got, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NotEqual(t, updated.Spec.Ports[0].NodePort, updated.Spec.Ports[1].NodePort)
}

func TestNodePortExhaustion(t *testing.T) {
	f := newDelFixture(t)
	services := f.cs.CoreV1().Services("default")
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "full"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort}}
	for n := int32(30000); n <= 32767; n++ {
		svc.Spec.Ports = append(svc.Spec.Ports, corev1.ServicePort{Name: "port-" + strconv.Itoa(int(n)), Port: n, NodePort: n})
	}
	_, err := services.Create(t.Context(), svc, metav1.CreateOptions{})
	require.NoError(t, err)
	svc.Name = "overflow"
	svc.Spec.Ports = []corev1.ServicePort{{Port: 80}}
	_, err = services.Create(t.Context(), svc, metav1.CreateOptions{})
	require.True(t, apierrors.IsInternalError(err), "exhaustion: %v", err)
}

func TestServiceHealthCheckCannotStealNodePort(t *testing.T) {
	f := newDelFixture(t)
	ctx := t.Context()
	services := f.cs.CoreV1().Services("default")
	owner, err := services.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "owner"}, Spec: corev1.ServiceSpec{
		Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Port: 80, NodePort: 30000}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	for _, kind := range []corev1.ServiceType{corev1.ServiceTypeClusterIP, corev1.ServiceTypeLoadBalancer} {
		other := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "other"}, Spec: corev1.ServiceSpec{
			Type: kind, HealthCheckNodePort: 30000, Ports: []corev1.ServicePort{{Port: 80}},
		}}
		if kind == corev1.ServiceTypeLoadBalancer {
			other.Spec.ExternalTrafficPolicy = corev1.ServiceExternalTrafficPolicyLocal
		}
		_, err = services.Create(ctx, other, metav1.CreateOptions{})
		require.True(t, apierrors.IsInvalid(err), "%s: %v", kind, err)
		owner.Labels = map[string]string{"attempt": string(kind)}
		owner, err = services.Update(ctx, owner, metav1.UpdateOptions{})
		require.NoError(t, err)
		require.Equal(t, int32(30000), owner.Spec.Ports[0].NodePort)
	}
}
