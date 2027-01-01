package kubernetes_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// requireInvalidField checks for a 422 whose only cause is the given field.
func requireInvalidField(t *testing.T, err error, field string) {
	t.Helper()

	require.True(t, apierrors.IsInvalid(err), "got %v", err)

	var status apierrors.APIStatus

	require.ErrorAs(t, err, &status)
	require.Len(t, status.Status().Details.Causes, 1)
	assert.Equal(t, field, status.Status().Details.Causes[0].Field)
	assert.True(t, strings.HasPrefix(err.Error(), status.Status().Details.Kind+` "`), "got %v", err)
}

func TestConfigMapKeyNames(t *testing.T) {
	ctx, maps := context.Background(), newDelFixture(t).cs.CoreV1().ConfigMaps("default")
	valid := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "demo"},
		Data:       map[string]string{"app.properties": "1", "TLS_KEY-1": "2"},
		BinaryData: map[string][]byte{"logo.png": {1}},
	}
	_, err := maps.Create(ctx, valid, metav1.CreateOptions{})
	require.NoError(t, err)

	for field, change := range map[string]func(*corev1.ConfigMap){
		"data[a b]":       func(cm *corev1.ConfigMap) { cm.Data = map[string]string{"ok": "1", "a b": "2"} },
		"data[..]":        func(cm *corev1.ConfigMap) { cm.Data = map[string]string{"..": "1"} },
		"binaryData[a/b]": func(cm *corev1.ConfigMap) { cm.BinaryData = map[string][]byte{"a/b": {1}} },
	} {
		wrong := valid.DeepCopy()
		change(wrong)

		_, err = maps.Update(ctx, wrong, metav1.UpdateOptions{})
		requireInvalidField(t, err, field)

		wrong.Name = "other"
		_, err = maps.Create(ctx, wrong, metav1.CreateOptions{})
		requireInvalidField(t, err, field)
	}

	_, err = maps.Patch(ctx, "demo", types.MergePatchType, []byte(`{"data":{"a b":"1"}}`), metav1.PatchOptions{})
	requireInvalidField(t, err, "data[a b]")

	_, err = maps.Patch(ctx, "applied", types.ApplyPatchType,
		[]byte(`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"applied"},"data":{"a b":"1"}}`),
		metav1.PatchOptions{FieldManager: "test"})
	requireInvalidField(t, err, "data[a b]")

	list, err := maps.List(ctx, metav1.ListOptions{FieldSelector: "metadata.name=demo"})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	assert.Equal(t, valid.Data, list.Items[0].Data)
}

func TestSecretKeyNames(t *testing.T) {
	ctx, secrets := context.Background(), newDelFixture(t).cs.CoreV1().Secrets("default")
	valid := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "demo"},
		Data:       map[string][]byte{"tls.key": {1}},
		StringData: map[string]string{"TLS_KEY-1": "2"},
	}
	_, err := secrets.Create(ctx, valid, metav1.CreateOptions{})
	require.NoError(t, err)

	for _, change := range []func(*corev1.Secret){
		func(s *corev1.Secret) { s.Data = map[string][]byte{"a b": {1}} },
		func(s *corev1.Secret) { s.StringData = map[string]string{"a b": "1"} },
	} {
		wrong := valid.DeepCopy()
		change(wrong)

		_, err = secrets.Update(ctx, wrong, metav1.UpdateOptions{})
		requireInvalidField(t, err, "data[a b]")

		wrong.Name = "other"
		_, err = secrets.Create(ctx, wrong, metav1.CreateOptions{})
		requireInvalidField(t, err, "data[a b]")
	}

	for _, patch := range []string{`{"data":{"a b":"MQ=="}}`, `{"stringData":{"a b":"1"}}`} {
		_, err = secrets.Patch(ctx, "demo", types.MergePatchType, []byte(patch), metav1.PatchOptions{})
		requireInvalidField(t, err, "data[a b]")
	}

	got, err := secrets.Get(ctx, "demo", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, map[string][]byte{"tls.key": {1}, "TLS_KEY-1": []byte("2")}, got.Data)
}
