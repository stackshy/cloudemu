package kubernetes_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestService_PortsAreChecked(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	services := f.cs.CoreV1().Services("default")

	const portRange = "must be between 1 and 65535, inclusive"

	cases := []struct {
		name string
		spec corev1.ServiceSpec
		want string
	}{
		{name: "one", spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 65535}}}},
		{name: "named", spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "a", Port: 80}, {Name: "b", Port: 81}}}},
		{name: "headless", spec: corev1.ServiceSpec{ClusterIP: corev1.ClusterIPNone}},
		{name: "external", spec: corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "example.com"}},
		{name: "none", want: "spec.ports: Required value"},
		{
			name: "high", spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 70000}}},
			want: "spec.ports[0].port: Invalid value: 70000: " + portRange,
		},
		{
			name: "zero", spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 0}}},
			want: "spec.ports[0].port: Invalid value: 0: " + portRange,
		},
		{
			name: "unnamed", spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "a", Port: 80}, {Port: 81}}},
			want: "spec.ports[1].name: Required value",
		},
		{
			name: "same-name", spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "a", Port: 80}, {Name: "a", Port: 81}}},
			want: `spec.ports[1].name: Duplicate value: "a"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: tc.name}, Spec: tc.spec}

			_, err := services.Create(ctx, svc, metav1.CreateOptions{})
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.True(t, apierrors.IsInvalid(err), "got %v", err)
			assert.EqualError(t, err, `Service "`+tc.name+`" is invalid: `+tc.want)

			_, err = services.Get(ctx, tc.name, metav1.GetOptions{})
			assert.True(t, apierrors.IsNotFound(err), "got %v", err)
		})
	}
}

func TestService_PortsAreCheckedOnChange(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	services := f.cs.CoreV1().Services("default")

	svc, err := services.Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	wrong := svc.DeepCopy()
	wrong.Spec.Ports = []corev1.ServicePort{{Port: 70000}}
	_, err = services.Update(ctx, wrong, metav1.UpdateOptions{})
	assert.True(t, apierrors.IsInvalid(err), "got %v", err)

	_, err = services.Patch(ctx, "web", types.MergePatchType, []byte(`{"spec":{"ports":[]}}`), metav1.PatchOptions{})
	assert.True(t, apierrors.IsInvalid(err), "got %v", err)

	got, err := services.Get(ctx, "web", metav1.GetOptions{})
	require.NoError(t, err)
	require.Len(t, got.Spec.Ports, 1)
	assert.Equal(t, int32(80), got.Spec.Ports[0].Port)

	_, err = services.Patch(ctx, "web", types.MergePatchType, []byte(`{"spec":{"ports":[{"port":81}]}}`), metav1.PatchOptions{})
	require.NoError(t, err)
}
