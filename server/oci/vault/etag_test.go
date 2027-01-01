package vault_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jsonBody(t *testing.T, body any) io.Reader {
	t.Helper()

	raw, err := json.Marshal(body)
	require.NoError(t, err)

	return bytes.NewReader(raw)
}

// doIfMatch sends a bodiless request carrying an if-match header.
func (f *fixture) doIfMatch(method, target, etag string) *httptest.ResponseRecorder {
	f.t.Helper()

	r := httptest.NewRequest(method, target, http.NoBody)
	r.Header.Set("If-Match", etag)

	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)

	return w
}

func TestEnableAndDisableKeyOverTheWire(t *testing.T) {
	f := newFixture(t)
	key := "/20180608/keys/" + f.newKey(f.newVault())

	w := f.do(http.MethodPost, key+"/actions/disable", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "DISABLED", decode(t, w)["lifecycleState"])
	assert.NotEmpty(t, w.Header().Get("etag"))

	w = f.do(http.MethodPost, key+"/actions/disable", nil)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "IncorrectState", decode(t, w)["code"])

	w = f.do(http.MethodPost, key+"/actions/enable", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "ENABLED", decode(t, w)["lifecycleState"])
}

// The order Terraform's oracle/oci provider uses for desired_state = "ENABLED":
// UpdateKey with the key's unchanged fields, then EnableKey.
func TestTerraformReenablesADisabledKey(t *testing.T) {
	f := newFixture(t)
	key := "/20180608/keys/" + f.newKey(f.newVault())
	name := decode(t, f.do(http.MethodGet, key, nil))["displayName"]

	w := f.do(http.MethodPost, key+"/actions/disable", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	etag := w.Header().Get("etag")

	w = f.do(http.MethodPut, key, map[string]any{"displayName": name, "freeformTags": map[string]string{}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "DISABLED", decode(t, w)["lifecycleState"])
	assert.Equal(t, etag, w.Header().Get("etag"))

	w = f.do(http.MethodPost, key+"/actions/enable", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "ENABLED", decode(t, w)["lifecycleState"])

	require.Equal(t, http.StatusOK, f.do(http.MethodPost, key+"/actions/disable", nil).Code)

	w = f.do(http.MethodPut, key, map[string]any{"displayName": "renamed"})
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

func TestKeyVersionScheduledDeletionOverTheWire(t *testing.T) {
	f := newFixture(t)
	key := "/20180608/keys/" + f.newKey(f.newVault())
	first := decode(t, f.do(http.MethodGet, key, nil))["currentKeyVersion"].(string)
	version := key + "/keyVersions/" + first

	w := f.do(http.MethodPost, version+"/actions/scheduleDeletion", nil)
	assert.Equal(t, http.StatusConflict, w.Code, "the current version is refused")

	require.Equal(t, http.StatusOK, f.do(http.MethodPost, key+"/keyVersions", nil).Code)

	w = f.do(http.MethodPost, version+"/actions/scheduleDeletion",
		map[string]any{"timeOfDeletion": "2026-01-02T00:00:00Z"})
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = f.do(http.MethodPost, version+"/actions/scheduleDeletion",
		map[string]any{"timeOfDeletion": "2026-01-10T00:00:00Z"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	body := decode(t, w)
	assert.Equal(t, "PENDING_DELETION", body["lifecycleState"])
	assert.Equal(t, "2026-01-10T00:00:00Z", body["timeOfDeletion"])
	assert.Equal(t, w.Header().Get("etag"), f.do(http.MethodGet, version, nil).Header().Get("etag"))

	w = f.do(http.MethodPost, version+"/actions/cancelDeletion", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	body = decode(t, w)
	assert.Equal(t, "ENABLED", body["lifecycleState"])
	assert.NotContains(t, body, "timeOfDeletion")
}

// Each resource's GET carries the etag its mutations are guarded by.
func TestIfMatchOverTheWire(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "s", "v1")

	old := decode(t, f.do(http.MethodGet, "/20180608/keys/"+keyID, nil))["currentKeyVersion"].(string)
	require.Equal(t, http.StatusOK, f.do(http.MethodPost, "/20180608/keys/"+keyID+"/keyVersions", nil).Code)

	// Two more versions make version 1 DEPRECATED, so it can be scheduled for deletion.
	for _, content := range []string{"djI=", "djM="} {
		w := f.do(http.MethodPut, "/20180608/secrets/"+secretID, map[string]any{
			"secretContent": map[string]any{"contentType": "BASE64", "content": content},
		})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}

	for _, resource := range []string{
		"/20180608/keys/" + keyID + "/keyVersions/" + old,
		"/20180608/keys/" + keyID,
		"/20180608/secrets/" + secretID + "/version/1",
		"/20180608/secrets/" + secretID,
		"/20180608/vaults/" + vaultID,
	} {
		etag := f.do(http.MethodGet, resource, nil).Header().Get("etag")
		require.NotEmpty(t, etag, resource)

		w := f.doIfMatch(http.MethodPost, resource+"/actions/scheduleDeletion", "stale")
		require.Equal(t, http.StatusPreconditionFailed, w.Code, resource)
		assert.Equal(t, "NoEtagMatch", decode(t, w)["code"])

		w = f.doIfMatch(http.MethodPost, resource+"/actions/scheduleDeletion", etag)
		require.Less(t, w.Code, http.StatusMultipleChoices, "%s: %s", resource, w.Body.String())

		next := w.Header().Get("etag")
		assert.NotEqual(t, etag, next)

		w = f.doIfMatch(http.MethodPost, resource+"/actions/cancelDeletion", next)
		require.Less(t, w.Code, http.StatusMultipleChoices, "%s: %s", resource, w.Body.String())
	}

	bundle := f.do(http.MethodGet, "/20190301/secretbundles/"+secretID+"?versionNumber=1", nil)
	version := f.do(http.MethodGet, "/20180608/secrets/"+secretID+"/version/1", nil)
	assert.Equal(t, version.Header().Get("etag"), bundle.Header().Get("etag"))
}

func TestChangeCompartmentHonorsIfMatch(t *testing.T) {
	f := newFixture(t)
	vault := "/20180608/vaults/" + f.newVault()

	r := func(etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, vault+"/actions/changeCompartment",
			jsonBody(t, map[string]any{"compartmentId": otherCompartment}))
		req.Header.Set("If-Match", etag)

		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, req)

		return w
	}

	stale := r("stale")
	assert.Equal(t, http.StatusPreconditionFailed, stale.Code)
	assert.Empty(t, stale.Header().Get("opc-work-request-id"), "a refused move records no work request")

	moved := r(f.do(http.MethodGet, vault, nil).Header().Get("etag"))
	require.Equal(t, http.StatusAccepted, moved.Code, moved.Body.String())
	assert.Equal(t, f.do(http.MethodGet, vault, nil).Header().Get("etag"), moved.Header().Get("etag"))
}
