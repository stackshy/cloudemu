package kubernetes_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// testClaimSpec is a valid claim for one gibibyte.
func testClaimSpec() corev1.PersistentVolumeClaimSpec {
	return claimSpec("1Gi", corev1.ReadWriteOnce)
}

func claimSpec(size string, modes ...corev1.PersistentVolumeAccessMode) corev1.PersistentVolumeClaimSpec {
	spec := corev1.PersistentVolumeClaimSpec{AccessModes: modes}
	if size != "" {
		spec.Resources.Requests = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(size)}
	}

	return spec
}

func TestPersistentVolumeClaimIsChecked(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	claims := f.cs.CoreV1().PersistentVolumeClaims("default")

	const (
		noMode  = "spec.accessModes: Required value: at least 1 access mode is required"
		badMode = `spec.accessModes: Unsupported value: "WriteSometimes": supported values: ` +
			`"ReadOnlyMany", "ReadWriteMany", "ReadWriteOnce", "ReadWriteOncePod"`
		noSize = "spec.resources[storage]: Required value"
	)

	cases := []struct {
		name string
		spec corev1.PersistentVolumeClaimSpec
		want string
	}{
		{name: "one-mode", spec: testClaimSpec()},
		{name: "three-modes", spec: claimSpec("1Gi", corev1.ReadWriteOnce, corev1.ReadOnlyMany, corev1.ReadWriteMany)},
		{name: "one-pod", spec: claimSpec("1Gi", corev1.ReadWriteOncePod)},
		{name: "no-mode", spec: claimSpec("1Gi"), want: noMode},
		{name: "made-up-mode", spec: claimSpec("1Gi", "WriteSometimes"), want: badMode},
		{
			name: "one-pod-and-more", spec: claimSpec("1Gi", corev1.ReadWriteOncePod, corev1.ReadWriteOnce),
			want: "spec.accessModes: Forbidden: may not use ReadWriteOncePod with other access modes",
		},
		{name: "no-size", spec: claimSpec("", corev1.ReadWriteOnce), want: noSize},
		{
			name: "zero-size", spec: claimSpec("0", corev1.ReadWriteOnce),
			want: `spec.resources[storage]: Invalid value: "0": must be greater than zero`,
		},
		{name: "nothing", want: "[" + noMode + ", " + noSize + "]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := claims.Create(ctx, &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Name: tc.name}, Spec: tc.spec,
			}, metav1.CreateOptions{})
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.True(t, apierrors.IsInvalid(err), "got %v", err)
			assert.EqualError(t, err, `PersistentVolumeClaim "`+tc.name+`" is invalid: `+tc.want)

			_, err = claims.Get(ctx, tc.name, metav1.GetOptions{})
			assert.True(t, apierrors.IsNotFound(err), "got %v", err)
		})
	}
}

func TestPersistentVolumeClaimWithUnreadableSize(t *testing.T) {
	f := newDelFixture(t)

	err := f.cs.CoreV1().RESTClient().Post().Namespace("default").Resource("persistentvolumeclaims").
		SetHeader("Content-Type", "application/json").
		Body([]byte(`{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": {"name": "big"},
			"spec": {"accessModes": ["ReadWriteOnce"], "resources": {"requests": {"storage": "big"}}}}`)).
		Do(context.Background()).Error()
	assert.True(t, apierrors.IsBadRequest(err), "got %v", err)
}
