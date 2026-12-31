package kubernetes_test

import (
	"bytes"
	"net/http"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
			}

			// A PUT that leaves out the data and immutable clears them.
			wantStatus(t, do(t, http.MethodPut, url, []byte(`{"metadata":{"name":"demo"}}`)), http.StatusUnprocessableEntity)
			wantStatus(t, do(t, http.MethodPut, url, []byte(k.create)), http.StatusOK)
			wantStatus(t, mergePatch(t, url, `{"metadata":{"labels":{"l":"1"},"annotations":{"n":"1"}}}`), http.StatusOK)

			// Only deleting it makes room for other data.
			wantStatus(t, do(t, http.MethodDelete, url, nil), http.StatusOK)
			wantStatus(t, do(t, http.MethodPost, list, []byte(`{"metadata":{"name":"demo"}}`)), http.StatusCreated)
			wantStatus(t, mergePatch(t, url, `{"data":{"a":"Mg=="}}`), http.StatusOK)
			wantStatus(t, mergePatch(t, url, `{"immutable":true}`), http.StatusOK)
		})
	}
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
