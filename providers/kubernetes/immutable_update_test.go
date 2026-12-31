package kubernetes_test

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// TestImmutableConfigMapAndSecret changes an immutable object by PATCH and PUT:
// its data and the immutable field are refused with 422, its metadata is not.
func TestImmutableConfigMapAndSecret(t *testing.T) {
	kinds := []struct {
		plural, create string
		refused        map[string]string // merge patch -> field in the error
	}{
		{
			plural: "configmaps",
			create: `{"metadata":{"name":"demo"},"immutable":true,"data":{"a":"1"},"binaryData":{"b":"MQ=="}}`,
			refused: map[string]string{
				`{"data":{"a":"2"}}`:          "data",
				`{"data":{"new":"1"}}`:        "data",
				`{"data":null}`:               "data",
				`{"binaryData":{"b":"Mg=="}}`: "binaryData",
				`{"immutable":false}`:         "immutable",
				`{"immutable":null}`:          "immutable",
			},
		},
		{
			plural: "secrets",
			create: `{"metadata":{"name":"demo"},"immutable":true,"data":{"a":"MQ=="}}`,
			refused: map[string]string{
				`{"data":{"a":"Mg=="}}`:    "data",
				`{"stringData":{"a":"2"}}`: "data",
				`{"immutable":false}`:      "immutable",
				`{"immutable":null}`:       "immutable",
			},
		},
	}

	for _, k := range kinds {
		t.Run(k.plural, func(t *testing.T) {
			base, cleanup := newFixture(t)
			t.Cleanup(cleanup)

			list := base + "/api/v1/namespaces/default/" + k.plural
			url := list + "/demo"

			wantStatus(t, do(t, http.MethodPost, list, []byte(k.create)), http.StatusCreated)

			created := getObject(t, url)

			for patch, wantField := range k.refused {
				var status metav1.Status

				resp := mergePatch(t, url, patch)
				if resp.StatusCode != http.StatusUnprocessableEntity {
					t.Errorf("patch %s: got %d, want 422", patch, resp.StatusCode)
				}

				mustDecode(t, resp.Body, &status)

				if status.Reason != metav1.StatusReasonInvalid || status.Details == nil ||
					len(status.Details.Causes) != 1 || status.Details.Causes[0].Field != wantField {
					t.Errorf("patch %s: got status %+v, want Invalid for %s", patch, status, wantField)
				}

				assert.Equal(t, created, getObject(t, url), "stored after %s", patch)
			}

			// A PUT that leaves out the data and immutable clears them.
			wantStatus(t, do(t, http.MethodPut, url, []byte(`{"metadata":{"name":"demo"}}`)), http.StatusUnprocessableEntity)
			assert.Equal(t, created, getObject(t, url), "stored after the refused PUT")

			put := wantStored(t, url, do(t, http.MethodPut, url, []byte(k.create)))
			patched := wantStored(t, url, mergePatch(t, url, `{"metadata":{"labels":{"l":"1"},"annotations":{"n":"1"}}}`))

			meta, _ := patched["metadata"].(map[string]any)
			assert.Equal(t, map[string]any{"l": "1"}, meta["labels"])
			assert.Equal(t, map[string]any{"n": "1"}, meta["annotations"])

			for _, field := range []string{"data", "binaryData", "immutable"} {
				assert.Equal(t, created[field], put[field], field)
				assert.Equal(t, created[field], patched[field], field)
			}

			// Only deleting it makes room for other data.
			wantStatus(t, do(t, http.MethodDelete, url, nil), http.StatusOK)
			wantStatus(t, do(t, http.MethodPost, list, []byte(`{"metadata":{"name":"demo"}}`)), http.StatusCreated)

			patched = wantStored(t, url, mergePatch(t, url, `{"data":{"a":"Mg=="}}`))
			assert.Equal(t, map[string]any{"a": "Mg=="}, patched["data"])

			patched = wantStored(t, url, mergePatch(t, url, `{"immutable":true}`))
			assert.Equal(t, map[string]any{"a": "Mg=="}, patched["data"])
			assert.Equal(t, true, patched["immutable"])
		})
	}
}

// TestImmutableConfigMap_ClientGo checks the error client-go gets for new data.
func TestImmutableConfigMap_ClientGo(t *testing.T) {
	ctx := t.Context()
	configMaps := newDelFixture(t).cs.CoreV1().ConfigMaps("default")
	immutable := true

	created, err := configMaps.Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "demo"}, Immutable: &immutable, Data: map[string]string{"a": "1"},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	changed := created.DeepCopy()
	changed.Data["a"] = "2"

	_, err = configMaps.Update(ctx, changed, metav1.UpdateOptions{})
	wantInvalidData(t, err)

	_, err = configMaps.Patch(ctx, "demo", types.StrategicMergePatchType, []byte(`{"data":{"a":"2"}}`), metav1.PatchOptions{})
	wantInvalidData(t, err)

	stored, err := configMaps.Get(ctx, "demo", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, created, stored)
}

// TestImmutableSecret_ClientGo checks the error client-go gets for new data.
func TestImmutableSecret_ClientGo(t *testing.T) {
	ctx := t.Context()
	secrets := newDelFixture(t).cs.CoreV1().Secrets("default")
	immutable := true

	created, err := secrets.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "demo"}, Immutable: &immutable, Data: map[string][]byte{"a": []byte("1")},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	changed := created.DeepCopy()
	changed.Data["a"] = []byte("2")

	_, err = secrets.Update(ctx, changed, metav1.UpdateOptions{})
	wantInvalidData(t, err)

	_, err = secrets.Patch(ctx, "demo", types.StrategicMergePatchType, []byte(`{"stringData":{"a":"2"}}`), metav1.PatchOptions{})
	wantInvalidData(t, err)

	stored, err := secrets.Get(ctx, "demo", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, created, stored)
}

// wantInvalidData checks that err is the apiserver's Invalid error for data.
func wantInvalidData(t *testing.T, err error) {
	t.Helper()

	require.True(t, apierrors.IsInvalid(err), "got %v, want Invalid", err)

	cause, ok := apierrors.StatusCause(err, metav1.CauseTypeForbidden)
	require.True(t, ok, "got %v, want a Forbidden cause", err)
	assert.Equal(t, "data", cause.Field)
}

// wantStored checks that a write answered 200 with the object now at url, and
// returns that object.
func wantStored(t *testing.T, url string, resp *http.Response) map[string]any {
	t.Helper()

	returned := decodeMap(t, resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, "%v", returned)
	assert.Equal(t, getObject(t, url), returned)

	return returned
}

func getObject(t *testing.T, url string) map[string]any {
	t.Helper()

	return decodeMap(t, do(t, http.MethodGet, url, nil).Body)
}

func mergePatch(t *testing.T, url, patch string) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, url, bytes.NewReader([]byte(patch)))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/merge-patch+json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	return resp
}

func wantStatus(t *testing.T, resp *http.Response, want int) {
	t.Helper()

	defer resp.Body.Close()

	if resp.StatusCode != want {
		t.Errorf("%s %s: got %d, want %d", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want)
	}
}
