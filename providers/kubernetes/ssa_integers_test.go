package kubernetes_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func applyPatch(t *testing.T, f delFixture, path, body string) string {
	t.Helper()

	code, out := rawStatus(t, http.MethodPatch, f.base+path+"?fieldManager=test", "application/apply-patch+yaml", body)
	require.Less(t, code, http.StatusMultipleChoices, out)

	return out
}

func TestServerSideApplyKeepsIntegers(t *testing.T) {
	f := newDelFixture(t)
	ctx := context.Background()
	path := "/apis/apps/v1/namespaces/default/statefulsets/db"
	body := func(replicas string) string {
		return `{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"name":"db"},"spec":{"replicas":` + replicas +
			`,"serviceName":"db","selector":{"matchLabels":{"app":"db"}},"template":{"metadata":{"labels":{"app":"db"}},` +
			`"spec":{"containers":[{"name":"c","image":"nginx"}]}}}}`
	}

	// Create, then update, by apply.
	applyPatch(t, f, path, body("3"))
	assert.Len(t, f.pods(t), 3)

	applyPatch(t, f, path, body("4"))
	assert.Len(t, f.pods(t), 4)

	set, err := f.cs.AppsV1().StatefulSets("default").Get(ctx, "db", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, int32(4), *set.Spec.Replicas)
	assert.Equal(t, int32(4), set.Status.ReadyReplicas)

	_, err = f.cs.AppsV1().StatefulSets("default").Patch(ctx, "db", types.MergePatchType,
		[]byte(`{"spec":{"replicas":2}}`), metav1.PatchOptions{})
	require.NoError(t, err)
	assert.Len(t, f.pods(t), 2)

	// A custom resource keeps a large integer exactly.
	createWidgetCRDWithFinalizer(t, f.base)

	out := applyPatch(t, f, "/apis/example.com/v1/namespaces/default/widgets/w",
		`{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"w"},"spec":{"big":9007199254740993,"ratio":0.5}}`)
	assert.Contains(t, out, "9007199254740993")
	assert.Contains(t, out, "0.5")
}
