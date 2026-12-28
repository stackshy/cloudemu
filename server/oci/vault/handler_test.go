package vault_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/servetest/workrequests"
	vaultprovider "github.com/stackshy/cloudemu/v2/providers/oci/vault"
	ocivault "github.com/stackshy/cloudemu/v2/server/oci/vault"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const (
	compartment      = "ocid1.compartment.oc1..aaaaaaaatest"
	otherCompartment = "ocid1.compartment.oc1..aaaaaaaaother"
)

// Compile-time check that the OCI Vault mock carries the OCI-only capabilities
// the handler discovers by type assertion.
var _ ocivault.Extras = (*vaultprovider.Mock)(nil)

type fixture struct {
	t       *testing.T
	handler *ocivault.Handler
	mock    *vaultprovider.Mock
	work    *workrequests.Registry
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	opts := config.NewOptions(
		config.WithClock(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))),
		config.WithRegion("us-ashburn-1"),
		config.WithCompartmentID(compartment),
	)
	mock := vaultprovider.New(opts)
	work := workrequests.New(opts)

	return &fixture{t: t, handler: ocivault.New(vaultprovider.NewAPI(mock, work.Chain, "vault")), mock: mock, work: work}
}

func (f *fixture) do(method, target string, body any) *httptest.ResponseRecorder {
	f.t.Helper()

	var reader *bytes.Reader

	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(f.t, err)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	r := httptest.NewRequest(method, target, reader)
	w := httptest.NewRecorder()
	workrequests.Serve(f.handler).ServeHTTP(w, r)

	return w
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()

	out := map[string]any{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))

	return out
}

func decodeList(t *testing.T, w *httptest.ResponseRecorder) []map[string]any {
	t.Helper()

	var out []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))

	return out
}

// newVault creates a vault over the wire and returns its OCID.
func (f *fixture) newVault() string {
	f.t.Helper()

	w := f.do(http.MethodPost, "/20180608/vaults", map[string]any{
		"compartmentId": compartment,
		"displayName":   "test-vault",
	})
	require.Equal(f.t, http.StatusOK, w.Code, w.Body.String())

	return decode(f.t, w)["id"].(string)
}

// newKey creates a key in a vault over the wire and returns its OCID.
func (f *fixture) newKey(vaultID string) string {
	f.t.Helper()

	w := f.do(http.MethodPost, "/20180608/keys?vaultId="+vaultID, map[string]any{
		"compartmentId": compartment,
		"displayName":   "test-key",
		"keyShape":      map[string]any{"algorithm": "AES", "length": 32},
	})
	require.Equal(f.t, http.StatusOK, w.Code, w.Body.String())

	return decode(f.t, w)["id"].(string)
}

// newSecret creates a secret over the wire and returns its OCID.
func (f *fixture) newSecret(vaultID, keyID, name, value string) string {
	f.t.Helper()

	w := f.do(http.MethodPost, "/20180608/secrets", map[string]any{
		"compartmentId": compartment,
		"vaultId":       vaultID,
		"keyId":         keyID,
		"secretName":    name,
		"secretContent": map[string]any{
			"contentType": "BASE64",
			"content":     base64.StdEncoding.EncodeToString([]byte(value)),
		},
	})
	require.Equal(f.t, http.StatusOK, w.Code, w.Body.String())

	return decode(f.t, w)["id"].(string)
}

func TestMatches(t *testing.T) {
	h := ocivault.New(vaultprovider.New(config.NewOptions()))

	tests := []struct {
		name   string
		path   string
		expect bool
	}{
		// The management prefix.
		{name: "vault collection", path: "/20180608/vaults", expect: true},
		{name: "one vault", path: "/20180608/vaults/ocid1.vault.oc1.iad.a", expect: true},
		{name: "vault action", path: "/20180608/vaults/ocid1.vault.oc1.iad.a/actions/scheduleDeletion", expect: true},
		{name: "key collection", path: "/20180608/keys", expect: true},
		{name: "key versions", path: "/20180608/keys/ocid1.key.oc1.iad.a/keyVersions", expect: true},
		{name: "secret collection", path: "/20180608/secrets", expect: true},
		{name: "secret by name", path: "/20180608/secrets/actions/getByName", expect: true},
		{name: "secret versions", path: "/20180608/secrets/ocid1.vaultsecret.oc1.iad.a/versions", expect: true},
		{
			name:   "secret version action",
			path:   "/20180608/secrets/ocid1.vaultsecret.oc1.iad.a/version/2/actions/scheduleDeletion",
			expect: true,
		},
		{name: "crypto endpoint", path: "/20180608/encrypt", expect: true},
		{name: "sign is claimed to disclose it", path: "/20180608/sign", expect: true},

		// The retrieval prefix.
		{name: "secret bundle", path: "/20190301/secretbundles/ocid1.vaultsecret.oc1.iad.a", expect: true},
		{name: "bundle versions", path: "/20190301/secretbundles/ocid1.vaultsecret.oc1.iad.a/versions", expect: true},
		{name: "bundle by name", path: "/20190301/secretbundles/actions/getByName", expect: true},

		// Not ours.
		{name: "work requests under our prefix", path: "/20180608/workRequests", expect: false},
		{name: "work request poll", path: "/20180608/workRequests/ocid1.workrequest.oc1.iad.a", expect: false},
		{name: "core networking", path: "/20160918/vcns", expect: false},
		{name: "identity", path: "/20160918/users", expect: false},
		{name: "another service's version prefix", path: "/20190301/secrets", expect: false},
		{name: "secrets management on the retrieval prefix", path: "/20190301/vaults", expect: false},
		{name: "bundles on the management prefix", path: "/20180608/secretbundles", expect: false},
		{name: "version only", path: "/20180608", expect: false},
		{name: "root", path: "/", expect: false},
		{name: "unknown collection", path: "/20180608/vaultUsage", expect: false},
		{
			name:   "too many segments",
			path:   "/20180608/secrets/a/version/2/actions/scheduleDeletion/extra",
			expect: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expect, servetest.Claims(h, httptest.NewRequest(http.MethodGet, tc.path, nil)))
		})
	}
}

// A driver that implements only the portable interface gets a clean 501 rather
// than a panic or a half-served response.
func TestDriverWithoutExtrasIs501(t *testing.T) {
	h := ocivault.New(portableOnly{})

	w := httptest.NewRecorder()
	workrequests.Serve(h).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/20180608/vaults?compartmentId="+compartment, nil))

	assert.Equal(t, http.StatusNotImplemented, w.Code)
	assert.Contains(t, w.Body.String(), "does not implement OCI Vault")
}

func TestVaultLifecycleOverTheWire(t *testing.T) {
	f := newFixture(t)

	created := f.do(http.MethodPost, "/20180608/vaults", map[string]any{
		"compartmentId": compartment,
		"displayName":   "wire-vault",
		"freeformTags":  map[string]string{"env": "test"},
	})
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())

	body := decode(t, created)
	id := body["id"].(string)

	assert.Equal(t, "wire-vault", body["displayName"])
	assert.Equal(t, "DEFAULT", body["vaultType"])
	assert.Equal(t, "ACTIVE", body["lifecycleState"])
	assert.True(t, strings.HasPrefix(body["wrappingkeyId"].(string), "ocid1.key."), body["wrappingkeyId"])
	assert.NotEmpty(t, created.Header().Get(ocirest.HeaderWorkRequestID))
	assert.NotEmpty(t, created.Header().Get(ocirest.HeaderRequestID))

	got := f.do(http.MethodGet, "/20180608/vaults/"+id, nil)
	require.Equal(t, http.StatusOK, got.Code)
	assert.Equal(t, id, decode(t, got)["id"])
	assert.Equal(t, body["wrappingkeyId"], decode(t, got)["wrappingkeyId"], "the wrapping key is stable")

	renamed := f.do(http.MethodPut, "/20180608/vaults/"+id, map[string]any{"displayName": "renamed"})
	require.Equal(t, http.StatusOK, renamed.Code)
	assert.Equal(t, "renamed", decode(t, renamed)["displayName"])

	scheduled := f.do(http.MethodPost, "/20180608/vaults/"+id+"/actions/scheduleDeletion", nil)
	require.Equal(t, http.StatusOK, scheduled.Code, scheduled.Body.String())
	assert.Equal(t, "PENDING_DELETION", decode(t, scheduled)["lifecycleState"])
	assert.NotEmpty(t, scheduled.Header().Get(ocirest.HeaderWorkRequestID))

	canceled := f.do(http.MethodPost, "/20180608/vaults/"+id+"/actions/cancelDeletion", nil)
	require.Equal(t, http.StatusOK, canceled.Code)
	assert.Equal(t, "ACTIVE", decode(t, canceled)["lifecycleState"])
}

func TestVaultErrors(t *testing.T) {
	f := newFixture(t)

	tests := []struct {
		name   string
		method string
		target string
		body   any
		expect int
	}{
		{
			name: "list without a compartment", method: http.MethodGet,
			target: "/20180608/vaults", expect: http.StatusBadRequest,
		},
		{
			name: "create without a compartment", method: http.MethodPost,
			target: "/20180608/vaults", body: map[string]any{"displayName": "v"},
			expect: http.StatusBadRequest,
		},
		{
			name: "create with defined tags", method: http.MethodPost,
			target: "/20180608/vaults",
			body: map[string]any{
				"compartmentId": compartment, "displayName": "v",
				"definedTags": map[string]any{"ns": map[string]any{"k": "v"}},
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "create restoring from a backup", method: http.MethodPost,
			target: "/20180608/vaults",
			body: map[string]any{
				"compartmentId": compartment, "displayName": "v",
				"restoreFromFile": map[string]any{"contentLength": 1},
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "unknown vault", method: http.MethodGet,
			target: "/20180608/vaults/ocid1.vault.oc1.iad.missing", expect: http.StatusNotFound,
		},
		{
			name: "unknown action", method: http.MethodPost,
			target: "/20180608/vaults/ocid1.vault.oc1.iad.a/actions/restore", expect: http.StatusNotFound,
		},
		{
			name: "delete is not an OCI vault operation", method: http.MethodDelete,
			target: "/20180608/vaults/ocid1.vault.oc1.iad.a", expect: http.StatusMethodNotAllowed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.method, tc.target, tc.body)
			assert.Equal(t, tc.expect, w.Code, w.Body.String())
			assert.NotEmpty(t, decode(t, w)["code"])
		})
	}
}

func TestMalformedBodyIsRejected(t *testing.T) {
	f := newFixture(t)

	r := httptest.NewRequest(http.MethodPost, "/20180608/vaults", bytes.NewReader([]byte("{")))
	w := httptest.NewRecorder()
	workrequests.Serve(f.handler).ServeHTTP(w, r)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "InvalidParameter", decode(t, w)["code"])
}

func TestListVaultsIsScopedToTheCompartment(t *testing.T) {
	f := newFixture(t)
	f.newVault()

	mine := f.do(http.MethodGet, "/20180608/vaults?compartmentId="+compartment, nil)
	require.Equal(t, http.StatusOK, mine.Code)
	assert.Len(t, decodeList(t, mine), 1)

	theirs := f.do(http.MethodGet, "/20180608/vaults?compartmentId="+otherCompartment, nil)
	require.Equal(t, http.StatusOK, theirs.Code)
	assert.Empty(t, decodeList(t, theirs))
}

func TestKeyLifecycleAndRotationOverTheWire(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)

	got := f.do(http.MethodGet, "/20180608/keys/"+keyID, nil)
	require.Equal(t, http.StatusOK, got.Code)

	body := decode(t, got)
	assert.Equal(t, vaultID, body["vaultId"])
	assert.Equal(t, "HSM", body["protectionMode"])

	first := body["currentKeyVersion"].(string)

	rotated := f.do(http.MethodPost, "/20180608/keys/"+keyID+"/keyVersions", nil)
	require.Equal(t, http.StatusOK, rotated.Code, rotated.Body.String())
	assert.NotEqual(t, first, decode(t, rotated)["id"])
	assert.NotEmpty(t, rotated.Header().Get(ocirest.HeaderWorkRequestID))

	versions := f.do(http.MethodGet, "/20180608/keys/"+keyID+"/keyVersions", nil)
	require.Equal(t, http.StatusOK, versions.Code)
	assert.Len(t, decodeList(t, versions), 2)

	one := f.do(http.MethodGet, "/20180608/keys/"+keyID+"/keyVersions/"+first, nil)
	require.Equal(t, http.StatusOK, one.Code)
	assert.Equal(t, first, decode(t, one)["id"])

	scheduled := f.do(http.MethodPost, "/20180608/keys/"+keyID+"/actions/scheduleDeletion",
		map[string]any{"timeOfDeletion": "2026-01-15T00:00:00Z"})
	require.Equal(t, http.StatusOK, scheduled.Code, scheduled.Body.String())
	assert.Equal(t, "PENDING_DELETION", decode(t, scheduled)["lifecycleState"])

	canceled := f.do(http.MethodPost, "/20180608/keys/"+keyID+"/actions/cancelDeletion", nil)
	require.Equal(t, http.StatusOK, canceled.Code)
	assert.Equal(t, "ENABLED", decode(t, canceled)["lifecycleState"])
}

func TestKeyErrors(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)

	tests := []struct {
		name   string
		method string
		target string
		body   any
		expect int
	}{
		{
			name: "list without a compartment", method: http.MethodGet,
			target: "/20180608/keys", expect: http.StatusBadRequest,
		},
		{
			name: "create without a shape", method: http.MethodPost,
			target: "/20180608/keys?vaultId=" + vaultID,
			body:   map[string]any{"compartmentId": compartment, "displayName": "k"},
			expect: http.StatusBadRequest,
		},
		{
			name: "create with an unknown algorithm", method: http.MethodPost,
			target: "/20180608/keys?vaultId=" + vaultID,
			body: map[string]any{
				"compartmentId": compartment, "displayName": "k",
				"keyShape": map[string]any{"algorithm": "TWOFISH", "length": 32},
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "auto rotation is not emulated", method: http.MethodPost,
			target: "/20180608/keys?vaultId=" + vaultID,
			body: map[string]any{
				"compartmentId": compartment, "displayName": "k",
				"keyShape":               map[string]any{"algorithm": "AES", "length": 32},
				"autoKeyRotationDetails": map[string]any{"rotationIntervalInDays": 30},
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "reshaping a key is refused", method: http.MethodPut,
			target: "/20180608/keys/" + keyID,
			body:   map[string]any{"keyShape": map[string]any{"algorithm": "AES", "length": 16}},
			expect: http.StatusBadRequest,
		},
		{
			name: "unknown key", method: http.MethodGet,
			target: "/20180608/keys/ocid1.key.oc1.iad.missing", expect: http.StatusNotFound,
		},
		{
			name: "unknown key version", method: http.MethodGet,
			target: "/20180608/keys/" + keyID + "/keyVersions/ocid1.keyversion.oc1.iad.x",
			expect: http.StatusNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.method, tc.target, tc.body)
			assert.Equal(t, tc.expect, w.Code, w.Body.String())
		})
	}
}

func TestSecretLifecycleOverTheWire(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "db-password", "hunter2")

	got := f.do(http.MethodGet, "/20180608/secrets/"+secretID, nil)
	require.Equal(t, http.StatusOK, got.Code)

	body := decode(t, got)
	assert.Equal(t, "db-password", body["secretName"])
	assert.InDelta(t, float64(1), body["currentVersionNumber"], 0.001)

	// The Vaults API has no GetSecretByName; a name lookup is ListSecrets?name=.
	byName := f.do(http.MethodGet, "/20180608/secrets?compartmentId="+compartment+"&name=db-password", nil)
	require.Equal(t, http.StatusOK, byName.Code, byName.Body.String())
	assert.Equal(t, secretID, decodeList(t, byName)[0]["id"])

	noAction := f.do(http.MethodGet, "/20180608/secrets/actions/getByName?vaultId="+vaultID+"&secretName=db-password", nil)
	assert.Equal(t, http.StatusNotFound, noAction.Code)

	listed := f.do(http.MethodGet, "/20180608/secrets?compartmentId="+compartment, nil)
	require.Equal(t, http.StatusOK, listed.Code)
	assert.Len(t, decodeList(t, listed), 1)

	elsewhere := f.do(http.MethodGet, "/20180608/secrets?compartmentId="+otherCompartment, nil)
	require.Equal(t, http.StatusOK, elsewhere.Code)
	assert.Empty(t, decodeList(t, elsewhere))

	// A new version through UpdateSecret, then the stages it produced.
	updated := f.do(http.MethodPut, "/20180608/secrets/"+secretID, map[string]any{
		"secretContent": map[string]any{
			"contentType": "BASE64",
			"content":     base64.StdEncoding.EncodeToString([]byte("hunter3")),
			"name":        "v2",
		},
	})
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	assert.InDelta(t, float64(2), decode(t, updated)["currentVersionNumber"], 0.001)

	versions := f.do(http.MethodGet, "/20180608/secrets/"+secretID+"/versions", nil)
	require.Equal(t, http.StatusOK, versions.Code)

	list := decodeList(t, versions)
	require.Len(t, list, 2)
	assert.Equal(t, []any{"PREVIOUS"}, list[0]["stages"])
	assert.Equal(t, []any{"CURRENT", "LATEST"}, list[1]["stages"])
	assert.Equal(t, "BASE64", list[0]["contentType"])

	one := f.do(http.MethodGet, "/20180608/secrets/"+secretID+"/version/1", nil)
	require.Equal(t, http.StatusOK, one.Code)
	assert.InDelta(t, float64(1), decode(t, one)["versionNumber"], 0.001)
}

// Scheduled deletion and its cancellation, both answered with headers only.
func TestSecretScheduledDeletionOverTheWire(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "doomed", "v")

	scheduled := f.do(http.MethodPost, "/20180608/secrets/"+secretID+"/actions/scheduleDeletion", nil)
	require.Equal(t, http.StatusNoContent, scheduled.Code, scheduled.Body.String())
	assert.NotEmpty(t, scheduled.Header().Get(ocirest.HeaderWorkRequestID))

	got := f.do(http.MethodGet, "/20180608/secrets/"+secretID, nil)
	require.Equal(t, http.StatusOK, got.Code)
	assert.Equal(t, "PENDING_DELETION", decode(t, got)["lifecycleState"])
	assert.Equal(t, "2026-01-31T00:00:00Z", decode(t, got)["timeOfDeletion"])

	again := f.do(http.MethodPost, "/20180608/secrets/"+secretID+"/actions/scheduleDeletion", nil)
	assert.Equal(t, http.StatusConflict, again.Code)

	canceled := f.do(http.MethodPost, "/20180608/secrets/"+secretID+"/actions/cancelDeletion", nil)
	require.Equal(t, http.StatusNoContent, canceled.Code)

	back := f.do(http.MethodGet, "/20180608/secrets/"+secretID, nil)
	assert.Equal(t, "ACTIVE", decode(t, back)["lifecycleState"])
}

// A secret pending deletion keeps its name, which real OCI reports as 400
// InvalidParameter, and serves no bundle by OCID or by name.
func TestPendingSecretOverTheWire(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "revoked", "v")

	scheduled := f.do(http.MethodPost, "/20180608/secrets/"+secretID+"/actions/scheduleDeletion", nil)
	require.Equal(t, http.StatusNoContent, scheduled.Code, scheduled.Body.String())

	recreated := f.do(http.MethodPost, "/20180608/secrets", map[string]any{
		"compartmentId": compartment, "vaultId": vaultID, "keyId": keyID,
		"secretName": "revoked",
		"secretContent": map[string]any{
			"contentType": "BASE64",
			"content":     base64.StdEncoding.EncodeToString([]byte("again")),
		},
	})
	assert.Equal(t, http.StatusBadRequest, recreated.Code, recreated.Body.String())
	assert.Equal(t, "InvalidParameter", decode(t, recreated)["code"])

	byID := f.do(http.MethodGet, "/20190301/secretbundles/"+secretID, nil)
	assert.Equal(t, http.StatusNotFound, byID.Code, byID.Body.String())

	byName := f.do(http.MethodPost,
		"/20190301/secretbundles/actions/getByName?vaultId="+vaultID+"&secretName=revoked", nil)
	assert.Equal(t, http.StatusNotFound, byName.Code, byName.Body.String())
}

// Scheduling a vault's deletion takes its keys with it; a key already due
// later than the vault is a conflict.
func TestVaultDeletionCascadesOverTheWire(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)

	scheduled := f.do(http.MethodPost, "/20180608/vaults/"+vaultID+"/actions/scheduleDeletion", nil)
	require.Equal(t, http.StatusOK, scheduled.Code, scheduled.Body.String())

	key := decode(t, f.do(http.MethodGet, "/20180608/keys/"+keyID, nil))
	assert.Equal(t, "PENDING_DELETION", key["lifecycleState"])
	assert.Equal(t, decode(t, scheduled)["timeOfDeletion"], key["timeOfDeletion"])

	require.Equal(t, http.StatusOK,
		f.do(http.MethodPost, "/20180608/vaults/"+vaultID+"/actions/cancelDeletion", nil).Code)
	assert.Equal(t, "ENABLED", decode(t, f.do(http.MethodGet, "/20180608/keys/"+keyID, nil))["lifecycleState"])

	require.Equal(t, http.StatusOK, f.do(http.MethodPost, "/20180608/keys/"+keyID+"/actions/scheduleDeletion",
		map[string]any{"timeOfDeletion": "2026-01-30T00:00:00Z"}).Code)

	early := f.do(http.MethodPost, "/20180608/vaults/"+vaultID+"/actions/scheduleDeletion",
		map[string]any{"timeOfDeletion": "2026-01-20T00:00:00Z"})
	assert.Equal(t, http.StatusConflict, early.Code, early.Body.String())
}

func TestSecretVersionScheduledDeletionOverTheWire(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "versioned", "one")

	require.Equal(t, http.StatusOK, f.do(http.MethodPut, "/20180608/secrets/"+secretID, map[string]any{
		"secretContent": map[string]any{
			"contentType": "BASE64",
			"content":     base64.StdEncoding.EncodeToString([]byte("two")),
		},
	}).Code)

	base := "/20180608/secrets/" + secretID + "/version/"

	current := f.do(http.MethodPost, base+"2/actions/scheduleDeletion", nil)
	assert.Equal(t, http.StatusConflict, current.Code, current.Body.String())

	scheduled := f.do(http.MethodPost, base+"1/actions/scheduleDeletion", nil)
	require.Equal(t, http.StatusNoContent, scheduled.Code, scheduled.Body.String())
	assert.NotEmpty(t, scheduled.Header().Get(ocirest.HeaderWorkRequestID))

	canceled := f.do(http.MethodPost, base+"1/actions/cancelDeletion", nil)
	require.Equal(t, http.StatusNoContent, canceled.Code)

	bad := f.do(http.MethodPost, base+"abc/actions/scheduleDeletion", nil)
	assert.Equal(t, http.StatusBadRequest, bad.Code)

	unknown := f.do(http.MethodPost, base+"1/actions/restore", nil)
	assert.Equal(t, http.StatusNotFound, unknown.Code)
}

func TestSecretErrors(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)

	content := map[string]any{"contentType": "BASE64", "content": base64.StdEncoding.EncodeToString([]byte("v"))}

	tests := []struct {
		name   string
		method string
		target string
		body   any
		expect int
	}{
		{
			name: "list without a compartment", method: http.MethodGet,
			target: "/20180608/secrets", expect: http.StatusBadRequest,
		},
		{
			name: "create without content", method: http.MethodPost, target: "/20180608/secrets",
			body: map[string]any{
				"compartmentId": compartment, "vaultId": vaultID, "keyId": keyID, "secretName": "s",
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "create with an unsupported content type", method: http.MethodPost, target: "/20180608/secrets",
			body: map[string]any{
				"compartmentId": compartment, "vaultId": vaultID, "keyId": keyID, "secretName": "s",
				"secretContent": map[string]any{"contentType": "PLAINTEXT", "content": "abc"},
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "create with content that is not base64", method: http.MethodPost, target: "/20180608/secrets",
			body: map[string]any{
				"compartmentId": compartment, "vaultId": vaultID, "keyId": keyID, "secretName": "s",
				"secretContent": map[string]any{"contentType": "BASE64", "content": "not base64!"},
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "secret rules are not emulated", method: http.MethodPost, target: "/20180608/secrets",
			body: map[string]any{
				"compartmentId": compartment, "vaultId": vaultID, "keyId": keyID, "secretName": "s",
				"secretContent": content,
				"secretRules":   []any{map[string]any{"ruleType": "SECRET_EXPIRY_RULE"}},
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "rotation config is not emulated", method: http.MethodPost, target: "/20180608/secrets",
			body: map[string]any{
				"compartmentId": compartment, "vaultId": vaultID, "keyId": keyID, "secretName": "s",
				"secretContent": content, "rotationConfig": map[string]any{"targetSystemDetails": map[string]any{}},
			},
			expect: http.StatusBadRequest,
		},
		{
			name: "unknown secret", method: http.MethodGet,
			target: "/20180608/secrets/ocid1.vaultsecret.oc1.iad.missing", expect: http.StatusNotFound,
		},
		{
			name: "bundle getByName without a vault", method: http.MethodPost,
			target: "/20190301/secretbundles/actions/getByName?secretName=s", expect: http.StatusBadRequest,
		},
		{
			name: "unknown collection action", method: http.MethodGet,
			target: "/20180608/secrets/actions/purge", expect: http.StatusNotFound,
		},
		{
			name: "delete is not an OCI secret operation", method: http.MethodDelete,
			target: "/20180608/secrets/ocid1.vaultsecret.oc1.iad.a", expect: http.StatusMethodNotAllowed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.method, tc.target, tc.body)
			assert.Equal(t, tc.expect, w.Code, w.Body.String())
		})
	}
}

func TestSecretBundleDataPlane(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "readable", "one")

	require.Equal(t, http.StatusOK, f.do(http.MethodPut, "/20180608/secrets/"+secretID, map[string]any{
		"secretContent": map[string]any{
			"contentType": "BASE64",
			"content":     base64.StdEncoding.EncodeToString([]byte("two")),
			"name":        "second",
		},
	}).Code)

	tests := []struct {
		name   string
		method string
		target string
		expect string
	}{
		{name: "current by default", target: "/20190301/secretbundles/" + secretID, expect: "two"},
		{name: "by number", target: "/20190301/secretbundles/" + secretID + "?versionNumber=1", expect: "one"},
		{name: "by name", target: "/20190301/secretbundles/" + secretID + "?secretVersionName=second", expect: "two"},
		{name: "by stage", target: "/20190301/secretbundles/" + secretID + "?stage=PREVIOUS", expect: "one"},
		{
			name:   "by vault and secret name",
			method: http.MethodPost,
			target: "/20190301/secretbundles/actions/getByName?vaultId=" + vaultID + "&secretName=readable",
			expect: "two",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			method := tc.method
			if method == "" {
				method = http.MethodGet
			}

			w := f.do(method, tc.target, nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())

			body := decode(t, w)
			content := body["secretBundleContent"].(map[string]any)
			assert.Equal(t, "BASE64", content["contentType"])

			raw, err := base64.StdEncoding.DecodeString(content["content"].(string))
			require.NoError(t, err)
			assert.Equal(t, tc.expect, string(raw))
		})
	}

	versions := f.do(http.MethodGet, "/20190301/secretbundles/"+secretID+"/versions", nil)
	require.Equal(t, http.StatusOK, versions.Code)
	assert.Len(t, decodeList(t, versions), 2)
}

func TestSecretBundleErrors(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "readable", "one")

	tests := []struct {
		name   string
		method string
		target string
		expect int
	}{
		{
			name: "unknown secret", method: http.MethodGet,
			target: "/20190301/secretbundles/ocid1.vaultsecret.oc1.iad.missing", expect: http.StatusNotFound,
		},
		{
			name: "two selectors at once", method: http.MethodGet,
			target: "/20190301/secretbundles/" + secretID + "?versionNumber=1&stage=CURRENT",
			expect: http.StatusBadRequest,
		},
		{
			name: "version number that is not a number", method: http.MethodGet,
			target: "/20190301/secretbundles/" + secretID + "?versionNumber=latest", expect: http.StatusBadRequest,
		},
		{
			name: "no version in that stage", method: http.MethodGet,
			target: "/20190301/secretbundles/" + secretID + "?stage=PENDING", expect: http.StatusNotFound,
		},
		{
			name: "writing through the data plane", method: http.MethodPost,
			target: "/20190301/secretbundles/" + secretID, expect: http.StatusMethodNotAllowed,
		},
		{
			name: "unknown data plane action", method: http.MethodPost,
			target: "/20190301/secretbundles/actions/list", expect: http.StatusNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.method, tc.target, nil)
			assert.Equal(t, tc.expect, w.Code, w.Body.String())
		})
	}
}

func TestChangeCompartmentRecordsAWorkRequest(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "movable", "v")

	for _, target := range []string{
		"/20180608/vaults/" + vaultID + "/actions/changeCompartment",
		"/20180608/keys/" + keyID + "/actions/changeCompartment",
		"/20180608/secrets/" + secretID + "/actions/changeCompartment",
	} {
		w := f.do(http.MethodPost, target, map[string]any{"compartmentId": otherCompartment})
		require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
		assert.NotEmpty(t, w.Header().Get(ocirest.HeaderWorkRequestID))
	}

	moved := f.do(http.MethodGet, "/20180608/secrets?compartmentId="+otherCompartment, nil)
	require.Equal(t, http.StatusOK, moved.Code)
	assert.Len(t, decodeList(t, moved), 1)

	assert.Len(t, f.work.List(otherCompartment), 3)

	bad := f.do(http.MethodPost, "/20180608/vaults/"+vaultID+"/actions/changeCompartment", map[string]any{})
	assert.Equal(t, http.StatusBadRequest, bad.Code)
}

// portableOnly implements the portable driver and nothing else.
type portableOnly struct{}

func (portableOnly) CreateSecret(_ context.Context, _ secretsdriver.SecretConfig, _ []byte) (
	*secretsdriver.SecretInfo, error) {
	return nil, nil //nolint:nilnil // never called; the handler 501s first.
}
func (portableOnly) DeleteSecret(context.Context, string) error { return nil }
func (portableOnly) GetSecret(context.Context, string) (*secretsdriver.SecretInfo, error) {
	return nil, nil //nolint:nilnil // never called; the handler 501s first.
}
func (portableOnly) ListSecrets(context.Context) ([]secretsdriver.SecretInfo, error) { return nil, nil }
func (portableOnly) PutSecretValue(context.Context, string, []byte) (*secretsdriver.SecretVersion, error) {
	return nil, nil //nolint:nilnil // never called; the handler 501s first.
}
func (portableOnly) GetSecretValue(context.Context, string, string) (*secretsdriver.SecretVersion, error) {
	return nil, nil //nolint:nilnil // never called; the handler 501s first.
}
func (portableOnly) ListSecretVersions(context.Context, string) ([]secretsdriver.SecretVersion, error) {
	return nil, nil
}

// Verbs a collection does not serve, and path shapes the handler claims via
// Matches but does not route, must answer cleanly rather than fall through.
func TestUnsupportedVerbsAndUnservedShapes(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "verbs", "v")

	tests := []struct {
		name   string
		method string
		target string
		expect int
	}{
		// Verbs the resource paths do not serve.
		{
			name: "delete a vault", method: http.MethodDelete,
			target: "/20180608/vaults/" + vaultID, expect: http.StatusMethodNotAllowed,
		},
		{
			name: "delete a key", method: http.MethodDelete,
			target: "/20180608/keys/" + keyID, expect: http.StatusMethodNotAllowed,
		},
		{
			name: "delete a secret", method: http.MethodDelete,
			target: "/20180608/secrets/" + secretID, expect: http.StatusMethodNotAllowed,
		},

		// Verbs the collections do not serve.
		{
			name: "delete the vault collection", method: http.MethodDelete,
			target: "/20180608/vaults", expect: http.StatusMethodNotAllowed,
		},
		{
			name: "delete the key collection", method: http.MethodDelete,
			target: "/20180608/keys", expect: http.StatusMethodNotAllowed,
		},
		{
			name: "delete the secret collection", method: http.MethodDelete,
			target: "/20180608/secrets", expect: http.StatusMethodNotAllowed,
		},
		{
			name: "put the key version collection", method: http.MethodPut,
			target: "/20180608/keys/" + keyID + "/keyVersions", expect: http.StatusMethodNotAllowed,
		},
		{
			name: "delete a key version", method: http.MethodDelete,
			target: "/20180608/keys/" + keyID + "/keyVersions/x", expect: http.StatusMethodNotAllowed,
		},

		// Actions are POST-only, the bundle getByName included.
		{
			name: "get a vault action", method: http.MethodGet,
			target: "/20180608/vaults/" + vaultID + "/actions/scheduleDeletion",
			expect: http.StatusMethodNotAllowed,
		},
		{
			name: "get a key action", method: http.MethodGet,
			target: "/20180608/keys/" + keyID + "/actions/scheduleDeletion",
			expect: http.StatusMethodNotAllowed,
		},
		{
			name: "get a secret action", method: http.MethodGet,
			target: "/20180608/secrets/" + secretID + "/actions/scheduleDeletion",
			expect: http.StatusMethodNotAllowed,
		},
		{
			name: "get the bundle getByName", method: http.MethodGet,
			target: "/20190301/secretbundles/actions/getByName?vaultId=" + vaultID + "&secretName=verbs",
			expect: http.StatusMethodNotAllowed,
		},
		{
			name: "post a secret version action as GET", method: http.MethodGet,
			target: "/20180608/secrets/" + secretID + "/version/1/actions/scheduleDeletion",
			expect: http.StatusMethodNotAllowed,
		},
		{
			name: "post a bundle read", method: http.MethodPost,
			target: "/20190301/secretbundles/" + secretID, expect: http.StatusMethodNotAllowed,
		},

		// Actions the collections do not define.
		{
			name: "unknown vault action", method: http.MethodPost,
			target: "/20180608/vaults/" + vaultID + "/actions/rotate", expect: http.StatusNotFound,
		},
		{
			name: "unknown key action", method: http.MethodPost,
			target: "/20180608/keys/" + keyID + "/actions/rotate", expect: http.StatusNotFound,
		},
		{
			name: "unknown key version action", method: http.MethodPost,
			target: "/20180608/keys/" + keyID + "/keyVersions/x/actions/enable", expect: http.StatusNotFound,
		},
		{
			name: "get a key version action", method: http.MethodGet,
			target: "/20180608/keys/" + keyID + "/keyVersions/x/actions/scheduleDeletion",
			expect: http.StatusMethodNotAllowed,
		},
		{
			name: "key version sub-shape that is not an action", method: http.MethodGet,
			target: "/20180608/keys/" + keyID + "/keyVersions/x/rotate/now", expect: http.StatusNotFound,
		},
		{
			name: "unknown secret action", method: http.MethodPost,
			target: "/20180608/secrets/" + secretID + "/actions/rotate", expect: http.StatusNotFound,
		},
		{
			name: "unknown secret collection action", method: http.MethodGet,
			target: "/20180608/secrets/actions/search", expect: http.StatusNotFound,
		},
		{
			name: "unknown secret version action", method: http.MethodPost,
			target: "/20180608/secrets/" + secretID + "/version/1/actions/promote",
			expect: http.StatusNotFound,
		},
		{
			name: "unknown bundle action", method: http.MethodPost,
			target: "/20190301/secretbundles/actions/search", expect: http.StatusNotFound,
		},

		// Path shapes the handler claims but does not serve.
		{
			name: "unknown vault sub-collection", method: http.MethodGet,
			target: "/20180608/vaults/" + vaultID + "/replicas", expect: http.StatusNotFound,
		},
		{
			name: "unknown key sub-collection", method: http.MethodGet,
			target: "/20180608/keys/" + keyID + "/replicas", expect: http.StatusNotFound,
		},
		{
			name: "unknown secret sub-collection", method: http.MethodGet,
			target: "/20180608/secrets/" + secretID + "/replicas", expect: http.StatusNotFound,
		},
		{
			name: "secret version sub-shape that is not an action", method: http.MethodGet,
			target: "/20180608/secrets/" + secretID + "/version/1/rotate/now",
			expect: http.StatusNotFound,
		},
		{
			name: "unknown bundle sub-collection", method: http.MethodGet,
			target: "/20190301/secretbundles/" + secretID + "/replicas", expect: http.StatusNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.method, tc.target, nil)
			assert.Equal(t, tc.expect, w.Code, w.Body.String())
		})
	}
}

// A malformed path under a claimed prefix is a 400, not a panic.
func TestMalformedPathIsRejected(t *testing.T) {
	f := newFixture(t)

	w := f.do(http.MethodGet, "/20180608/", nil)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// failingExtras satisfies Extras with a driver that fails every call, so the
// handler's error paths are reachable for the reads that cannot fail against
// the real mock.
type failingExtras struct {
	portableOnly
}

var errDriver = cerrors.New(cerrors.NotFound, "driver is unavailable")

func (failingExtras) CreateVault(context.Context, *secretsdriver.OCIVaultSpec) (*secretsdriver.OCIVaultInfo, error) {
	return nil, errDriver
}
func (failingExtras) GetVault(context.Context, string) (*secretsdriver.OCIVaultInfo, error) {
	return nil, errDriver
}
func (failingExtras) ListVaults(context.Context, string) ([]secretsdriver.OCIVaultInfo, error) {
	return nil, errDriver
}

func (failingExtras) UpdateVault(context.Context, string, secretsdriver.OCIVaultUpdate) (*secretsdriver.OCIVaultInfo, error) {
	return nil, errDriver
}

func (failingExtras) ScheduleVaultDeletion(context.Context, string, string, string) (*secretsdriver.OCIVaultInfo, error) {
	return nil, errDriver
}
func (failingExtras) CancelVaultDeletion(context.Context, string, string) (*secretsdriver.OCIVaultInfo, error) {
	return nil, errDriver
}
func (failingExtras) ChangeVaultCompartment(context.Context, string, string, string) (string, error) {
	return "", errDriver
}
func (failingExtras) VaultIDByLabel(context.Context, string) (string, bool) { return "", false }
func (failingExtras) KeyVaultID(context.Context, string) (string, bool)     { return "", false }
func (failingExtras) CreateKey(context.Context, *secretsdriver.OCIKeySpec) (*secretsdriver.OCIKeyInfo, error) {
	return nil, errDriver
}
func (failingExtras) GetKey(context.Context, string) (*secretsdriver.OCIKeyInfo, error) {
	return nil, errDriver
}
func (failingExtras) ListKeys(context.Context, string, string) ([]secretsdriver.OCIKeyInfo, error) {
	return nil, errDriver
}

func (failingExtras) UpdateKey(context.Context, string, secretsdriver.OCIVaultUpdate) (*secretsdriver.OCIKeyInfo, error) {
	return nil, errDriver
}

func (failingExtras) ScheduleKeyDeletion(context.Context, string, string, string) (*secretsdriver.OCIKeyInfo, error) {
	return nil, errDriver
}
func (failingExtras) CancelKeyDeletion(context.Context, string, string) (*secretsdriver.OCIKeyInfo, error) {
	return nil, errDriver
}
func (failingExtras) ChangeKeyCompartment(context.Context, string, string, string) (string, error) {
	return "", errDriver
}
func (failingExtras) EnableKey(context.Context, string, string) (*secretsdriver.OCIKeyInfo, error) {
	return nil, errDriver
}
func (failingExtras) DisableKey(context.Context, string, string) (*secretsdriver.OCIKeyInfo, error) {
	return nil, errDriver
}
func (failingExtras) ScheduleKeyVersionDeletion(context.Context, string, string, string, string) (
	*secretsdriver.OCIKeyVersionInfo, error) {
	return nil, errDriver
}
func (failingExtras) CancelKeyVersionDeletion(context.Context, string, string, string) (*secretsdriver.OCIKeyVersionInfo, error) {
	return nil, errDriver
}
func (failingExtras) CreateKeyVersion(context.Context, string) (*secretsdriver.OCIKeyVersionInfo, error) {
	return nil, errDriver
}

func (failingExtras) GetKeyVersion(context.Context, string, string) (*secretsdriver.OCIKeyVersionInfo, error) {
	return nil, errDriver
}
func (failingExtras) ListKeyVersions(context.Context, string) ([]secretsdriver.OCIKeyVersionInfo, error) {
	return nil, errDriver
}

func (failingExtras) CreateOCISecret(context.Context, *secretsdriver.OCISecretSpec) (*secretsdriver.OCISecretInfo, error) {
	return nil, errDriver
}
func (failingExtras) GetOCISecret(context.Context, string) (*secretsdriver.OCISecretInfo, error) {
	return nil, errDriver
}
func (failingExtras) ListOCISecrets(context.Context, string, string, string) ([]secretsdriver.OCISecretInfo, error) {
	return nil, errDriver
}

func (failingExtras) UpdateOCISecret(context.Context, string, *secretsdriver.OCISecretUpdate) (
	*secretsdriver.OCISecretInfo, error) {
	return nil, errDriver
}

func (failingExtras) ScheduleOCISecretDeletion(context.Context, string, string, string) (*secretsdriver.OCISecretInfo, error) {
	return nil, errDriver
}
func (failingExtras) CancelOCISecretDeletion(context.Context, string, string) (*secretsdriver.OCISecretInfo, error) {
	return nil, errDriver
}
func (failingExtras) ChangeSecretCompartment(context.Context, string, string, string) (string, error) {
	return "", errDriver
}
func (failingExtras) ListOCISecretVersions(context.Context, string) ([]secretsdriver.OCISecretVersionInfo, error) {
	return nil, errDriver
}

func (failingExtras) GetOCISecretVersion(context.Context, string, int64) (*secretsdriver.OCISecretVersionInfo, error) {
	return nil, errDriver
}

func (failingExtras) ScheduleSecretVersionDeletion(context.Context, string, int64, string, string) (
	*secretsdriver.OCISecretVersionInfo, error) {
	return nil, errDriver
}

func (failingExtras) CancelSecretVersionDeletion(context.Context, string, int64, string) (
	*secretsdriver.OCISecretVersionInfo, error) {
	return nil, errDriver
}

func (failingExtras) GetSecretBundle(context.Context, string, secretsdriver.OCIBundleSelector) (
	*secretsdriver.OCISecretBundle, error) {
	return nil, errDriver
}

func (failingExtras) GetSecretBundleByName(context.Context, string, string, secretsdriver.OCIBundleSelector) (
	*secretsdriver.OCISecretBundle, error) {
	return nil, errDriver
}

func (failingExtras) ListSecretBundleVersions(context.Context, string) ([]secretsdriver.OCISecretVersionInfo, error) {
	return nil, errDriver
}

func (failingExtras) Encrypt(context.Context, *secretsdriver.OCIEncryptInput) (*secretsdriver.OCIEncryptedData, error) {
	return nil, errDriver
}

func (failingExtras) Decrypt(context.Context, *secretsdriver.OCIDecryptInput) (*secretsdriver.OCIDecryptedData, error) {
	return nil, errDriver
}

func (failingExtras) GenerateDataKey(context.Context, *secretsdriver.OCIDataKeyInput) (*secretsdriver.OCIDataKey, error) {
	return nil, errDriver
}

func (failingExtras) Sign(context.Context, *secretsdriver.OCISignInput) (*secretsdriver.OCISignedData, error) {
	return nil, errDriver
}

func (failingExtras) Verify(context.Context, *secretsdriver.OCISignInput, []byte) (bool, error) {
	return false, errDriver
}

// Every route surfaces a driver failure rather than swallowing it or writing a
// half-formed success.
func TestDriverErrorsAreSurfaced(t *testing.T) {
	h := ocivault.New(failingExtras{})

	tests := []struct {
		name   string
		method string
		target string
		body   any
	}{
		{name: "create vault", method: http.MethodPost, target: "/20180608/vaults",
			body: map[string]any{"compartmentId": compartment, "displayName": "v"}},
		{name: "get vault", method: http.MethodGet, target: "/20180608/vaults/v1"},
		{name: "list vaults", method: http.MethodGet, target: "/20180608/vaults?compartmentId=" + compartment},
		{name: "update vault", method: http.MethodPut, target: "/20180608/vaults/v1",
			body: map[string]any{"displayName": "n"}},
		{name: "schedule vault deletion", method: http.MethodPost,
			target: "/20180608/vaults/v1/actions/scheduleDeletion"},
		{name: "cancel vault deletion", method: http.MethodPost,
			target: "/20180608/vaults/v1/actions/cancelDeletion"},
		{name: "change vault compartment", method: http.MethodPost,
			target: "/20180608/vaults/v1/actions/changeCompartment",
			body:   map[string]any{"compartmentId": otherCompartment}},

		{name: "create key", method: http.MethodPost, target: "/20180608/keys?vaultId=v1",
			body: map[string]any{"compartmentId": compartment, "displayName": "k",
				"keyShape": map[string]any{"algorithm": "AES", "length": 32}}},
		{name: "get key", method: http.MethodGet, target: "/20180608/keys/k1"},
		{name: "list keys", method: http.MethodGet, target: "/20180608/keys?compartmentId=" + compartment},
		{name: "update key", method: http.MethodPut, target: "/20180608/keys/k1",
			body: map[string]any{"displayName": "n"}},
		{name: "schedule key deletion", method: http.MethodPost,
			target: "/20180608/keys/k1/actions/scheduleDeletion"},
		{name: "cancel key deletion", method: http.MethodPost,
			target: "/20180608/keys/k1/actions/cancelDeletion"},
		{name: "change key compartment", method: http.MethodPost,
			target: "/20180608/keys/k1/actions/changeCompartment",
			body:   map[string]any{"compartmentId": otherCompartment}},
		{name: "enable key", method: http.MethodPost, target: "/20180608/keys/k1/actions/enable"},
		{name: "disable key", method: http.MethodPost, target: "/20180608/keys/k1/actions/disable"},
		{name: "schedule key version deletion", method: http.MethodPost,
			target: "/20180608/keys/k1/keyVersions/kv1/actions/scheduleDeletion"},
		{name: "cancel key version deletion", method: http.MethodPost,
			target: "/20180608/keys/k1/keyVersions/kv1/actions/cancelDeletion"},
		{name: "create key version", method: http.MethodPost, target: "/20180608/keys/k1/keyVersions"},
		{name: "list key versions", method: http.MethodGet, target: "/20180608/keys/k1/keyVersions"},
		{name: "get key version", method: http.MethodGet, target: "/20180608/keys/k1/keyVersions/kv1"},

		{name: "encrypt", method: http.MethodPost, target: "/20180608/encrypt",
			body: map[string]any{"keyId": "k1", "plaintext": "dg=="}},
		{name: "decrypt", method: http.MethodPost, target: "/20180608/decrypt",
			body: map[string]any{"keyId": "k1", "ciphertext": "dg=="}},
		{name: "generate data key", method: http.MethodPost, target: "/20180608/generateDataEncryptionKey",
			body: map[string]any{"keyId": "k1", "includePlaintextKey": true,
				"keyShape": map[string]any{"algorithm": "AES", "length": 32}}},
		{name: "sign", method: http.MethodPost, target: "/20180608/sign",
			body: map[string]any{"keyId": "k1", "message": "dg==", "signingAlgorithm": "ECDSA_SHA_256"}},
		{name: "verify", method: http.MethodPost, target: "/20180608/verify",
			body: map[string]any{"keyId": "k1", "keyVersionId": "kv1", "message": "dg==", "signature": "dg==",
				"signingAlgorithm": "ECDSA_SHA_256"}},

		{name: "create secret", method: http.MethodPost, target: "/20180608/secrets",
			body: map[string]any{"compartmentId": compartment, "vaultId": "v1", "keyId": "k1",
				"secretName": "s", "secretContent": map[string]any{"contentType": "BASE64", "content": "dg=="}}},
		{name: "get secret", method: http.MethodGet, target: "/20180608/secrets/s1"},
		{name: "list secrets", method: http.MethodGet, target: "/20180608/secrets?compartmentId=" + compartment},
		{name: "update secret", method: http.MethodPut, target: "/20180608/secrets/s1",
			body: map[string]any{"description": "d"}},
		{name: "schedule secret deletion", method: http.MethodPost,
			target: "/20180608/secrets/s1/actions/scheduleDeletion"},
		{name: "cancel secret deletion", method: http.MethodPost,
			target: "/20180608/secrets/s1/actions/cancelDeletion"},
		{name: "change secret compartment", method: http.MethodPost,
			target: "/20180608/secrets/s1/actions/changeCompartment",
			body:   map[string]any{"compartmentId": otherCompartment}},
		{name: "list secret versions", method: http.MethodGet, target: "/20180608/secrets/s1/versions"},
		{name: "get secret version", method: http.MethodGet, target: "/20180608/secrets/s1/version/1"},
		{name: "schedule secret version deletion", method: http.MethodPost,
			target: "/20180608/secrets/s1/version/1/actions/scheduleDeletion"},
		{name: "cancel secret version deletion", method: http.MethodPost,
			target: "/20180608/secrets/s1/version/1/actions/cancelDeletion"},

		{name: "get bundle", method: http.MethodGet, target: "/20190301/secretbundles/s1"},
		{name: "get bundle by name", method: http.MethodPost,
			target: "/20190301/secretbundles/actions/getByName?vaultId=v1&secretName=s"},
		{name: "list bundle versions", method: http.MethodGet,
			target: "/20190301/secretbundles/s1/versions"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var reader *bytes.Reader

			if tc.body != nil {
				raw, err := json.Marshal(tc.body)
				require.NoError(t, err)
				reader = bytes.NewReader(raw)
			} else {
				reader = bytes.NewReader(nil)
			}

			w := httptest.NewRecorder()
			workrequests.Serve(h).ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, reader))
			assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		})
	}
}

// A client walks a list by following opc-next-page until the header stops
// coming, and the last page carries no cursor.
func TestListPaginationWalksEveryPage(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)

	const total = 5

	for i := range total {
		f.newSecret(vaultID, keyID, "paged-"+strconv.Itoa(i), "v")
	}

	var (
		seen  []string
		page  string
		pages int
	)

	for {
		target := "/20180608/secrets?compartmentId=" + compartment + "&limit=2"
		if page != "" {
			target += "&page=" + page
		}

		w := f.do(http.MethodGet, target, nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		for _, item := range decodeList(t, w) {
			seen = append(seen, item["secretName"].(string))
		}

		pages++

		if page = w.Header().Get("opc-next-page"); page == "" {
			break
		}

		require.LessOrEqual(t, pages, total, "pagination did not terminate")
	}

	assert.Equal(t, 3, pages)
	assert.Len(t, seen, total)
	assert.Equal(t,
		[]string{"paged-0", "paged-1", "paged-2", "paged-3", "paged-4"}, seen)
}

// A page cursor past the end is an empty page, rendered as [] rather than null.
func TestPageBeyondTheEndIsEmpty(t *testing.T) {
	f := newFixture(t)
	f.newVault()

	w := f.do(http.MethodGet, "/20180608/vaults?compartmentId="+compartment+"&page=99", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, "[]", w.Body.String())
	assert.Empty(t, w.Header().Get("opc-next-page"))
}

// OCI scopes secret names to the vault, so the same name in a second vault is
// a second secret over the wire too.
func TestSameSecretNameInTwoVaults(t *testing.T) {
	f := newFixture(t)

	vaultA := f.newVault()
	keyA := f.newKey(vaultA)
	vaultB := f.newVault()
	keyB := f.newKey(vaultB)

	idA := f.newSecret(vaultA, keyA, "db-password", "from-a")
	idB := f.newSecret(vaultB, keyB, "db-password", "from-b")
	require.NotEqual(t, idA, idB)

	// The bundle getByName resolves within the vault it is given.
	for _, tc := range []struct{ vaultID, want string }{{vaultA, idA}, {vaultB, idB}} {
		w := f.do(http.MethodPost,
			"/20190301/secretbundles/actions/getByName?vaultId="+tc.vaultID+"&secretName=db-password", nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, tc.want, decode(t, w)["secretId"])
	}

	// Each secret keeps its own value.
	for _, tc := range []struct{ id, want string }{{idA, "from-a"}, {idB, "from-b"}} {
		w := f.do(http.MethodGet, "/20190301/secretbundles/"+tc.id, nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		content := decode(t, w)["secretBundleContent"].(map[string]any)
		raw, err := base64.StdEncoding.DecodeString(content["content"].(string))
		require.NoError(t, err)
		assert.Equal(t, tc.want, string(raw))
	}

	// The name is still taken within one vault.
	w := f.do(http.MethodPost, "/20180608/secrets", map[string]any{
		"compartmentId": compartment, "vaultId": vaultA, "keyId": keyA,
		"secretName": "db-password",
		"secretContent": map[string]any{
			"contentType": "BASE64",
			"content":     base64.StdEncoding.EncodeToString([]byte("dup")),
		},
	})
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
}

// Inputs the handler parses itself, before any driver call.
func TestHandlerLevelInputRejections(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "parsed", "v")

	tests := []struct {
		name   string
		method string
		target string
		body   any
		expect int
	}{
		{
			name: "version number is not a number", method: http.MethodGet,
			target: "/20180608/secrets/" + secretID + "/version/latest",
			expect: http.StatusBadRequest,
		},
		{
			name: "version number is zero", method: http.MethodGet,
			target: "/20180608/secrets/" + secretID + "/version/0",
			expect: http.StatusBadRequest,
		},
		{
			name: "version action on a bad version number", method: http.MethodPost,
			target: "/20180608/secrets/" + secretID + "/version/x/actions/scheduleDeletion",
			expect: http.StatusBadRequest,
		},
		{
			name: "bundle versionNumber is not a number", method: http.MethodGet,
			target: "/20190301/secretbundles/" + secretID + "?versionNumber=x",
			expect: http.StatusBadRequest,
		},
		{
			name: "malformed scheduleDeletion body", method: http.MethodPost,
			target: "/20180608/vaults/" + vaultID + "/actions/scheduleDeletion",
			body:   "not-an-object", expect: http.StatusBadRequest,
		},
		{
			name: "changeCompartment without a compartment", method: http.MethodPost,
			target: "/20180608/vaults/" + vaultID + "/actions/changeCompartment",
			body:   map[string]any{}, expect: http.StatusBadRequest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(tc.method, tc.target, tc.body)
			assert.Equal(t, tc.expect, w.Code, w.Body.String())
		})
	}
}

// Secrets management and KMS are separate OCI services sharing the /20180608
// prefix, and they answer their deletion actions differently: a secret's is 204
// with no body, a key's and a vault's are 200 carrying the entity. Pinned so
// the asymmetry is not "tidied" into consistency.
func TestDeletionActionStatusCodesMatchTheService(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "codes", "v")

	// Secrets: 204, no body.
	for _, action := range []string{"scheduleDeletion", "cancelDeletion"} {
		w := f.do(http.MethodPost, "/20180608/secrets/"+secretID+"/actions/"+action, nil)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		assert.Empty(t, w.Body.String())
		assert.NotEmpty(t, w.Header().Get("opc-work-request-id"))
	}

	// Keys and vaults: 200 with the entity.
	for _, tc := range []struct{ path, state string }{
		{"/20180608/keys/" + keyID, "ENABLED"},
		{"/20180608/vaults/" + vaultID, "ACTIVE"},
	} {
		scheduled := f.do(http.MethodPost, tc.path+"/actions/scheduleDeletion", nil)
		require.Equal(t, http.StatusOK, scheduled.Code, scheduled.Body.String())
		assert.Equal(t, "PENDING_DELETION", decode(t, scheduled)["lifecycleState"])

		canceled := f.do(http.MethodPost, tc.path+"/actions/cancelDeletion", nil)
		require.Equal(t, http.StatusOK, canceled.Code, canceled.Body.String())
		assert.Equal(t, tc.state, decode(t, canceled)["lifecycleState"])
	}
}

// doOnHost sends a request as if to another host, the way a KMS client sends
// to a vault's management endpoint.
func (f *fixture) doOnHost(host, method, target string, body any) *httptest.ResponseRecorder {
	f.t.Helper()

	raw, err := json.Marshal(body)
	require.NoError(f.t, err)

	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	req.Host = host

	w := httptest.NewRecorder()
	workrequests.Serve(f.handler).ServeHTTP(w, req)

	return w
}

// By default a vault's endpoints are the emulator's own address, which always
// resolves.
func TestVaultEndpointsDefaultToThePlainAddress(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()

	w := f.doOnHost("127.0.0.1:4571", http.MethodGet, "/20180608/vaults/"+vaultID, nil)
	require.Equal(t, http.StatusOK, w.Code)

	body := decode(t, w)
	assert.Equal(t, "http://127.0.0.1:4571", body["managementEndpoint"])
	assert.Equal(t, "http://127.0.0.1:4571", body["cryptoEndpoint"])
}

// With a label domain set, a vault's endpoints carry a short label under it,
// and a key request sent to the management endpoint is created in that vault
// without a vaultId.
func TestKeysResolveTheirVaultFromTheEndpointHost(t *testing.T) {
	f := newFixture(t)
	f.handler.SetEndpointDomain("kms.localhost")

	first := f.newVault()
	second := f.newVault()

	w := f.doOnHost("127.0.0.1:4571", http.MethodGet, "/20180608/vaults/"+second, nil)
	require.Equal(t, http.StatusOK, w.Code)

	body := decode(t, w)
	mgmt, _ := body["managementEndpoint"].(string)
	assert.Regexp(t, `^http://[0-9a-z]{13}-management\.kms\.localhost:4571$`, mgmt)
	assert.Regexp(t, `^http://[0-9a-z]{13}-crypto\.kms\.localhost:4571$`, body["cryptoEndpoint"])
	assert.NotContains(t, mgmt, second, "the label is short, not the whole OCID")

	host := strings.TrimPrefix(mgmt, "http://")
	keyBody := map[string]any{
		"compartmentId": compartment, "displayName": "k",
		"keyShape": map[string]any{"algorithm": "AES", "length": 32},
	}

	created := f.doOnHost(host, http.MethodPost, "/20180608/keys", keyBody)
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())
	assert.Equal(t, second, decode(t, created)["vaultId"])

	f.newKey(first)

	listed := f.doOnHost(host, http.MethodGet, "/20180608/keys?compartmentId="+compartment, nil)
	require.Equal(t, http.StatusOK, listed.Code)
	require.Len(t, decodeList(t, listed), 1, "the endpoint host narrows the list to its vault")

	// On the plain address with two vaults there is nothing to pick by.
	plain := f.do(http.MethodPost, "/20180608/keys", keyBody)
	assert.Equal(t, http.StatusBadRequest, plain.Code, plain.Body.String())
}

// Without a label domain a labeled host is not parsed: the request falls
// back to ?vaultId= and the single-vault rule.
func TestLabelHostsAreIgnoredWithoutADomain(t *testing.T) {
	f := newFixture(t)
	f.newVault()
	f.newVault()

	f.handler.SetEndpointDomain("kms.localhost")
	w := f.doOnHost("127.0.0.1:4571", http.MethodGet, "/20180608/vaults?compartmentId="+compartment, nil)
	require.Equal(t, http.StatusOK, w.Code)

	mgmt, _ := decodeList(t, w)[0]["managementEndpoint"].(string)
	f.handler.SetEndpointDomain("")

	created := f.doOnHost(strings.TrimPrefix(mgmt, "http://"), http.MethodPost, "/20180608/keys", map[string]any{
		"compartmentId": compartment, "displayName": "k",
		"keyShape": map[string]any{"algorithm": "AES", "length": 32},
	})
	assert.Equal(t, http.StatusBadRequest, created.Code, created.Body.String())
}

// A client on the plain address with a single vault reaches it without a
// vaultId.
func TestKeysFallBackToTheOnlyVault(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()

	w := f.do(http.MethodPost, "/20180608/keys", map[string]any{
		"compartmentId": compartment, "displayName": "k",
		"keyShape": map[string]any{"algorithm": "AES", "length": 32},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, vaultID, decode(t, w)["vaultId"])
}

// The plain-address fallback refuses whenever it cannot be sure which vault a
// key request is for, and maps a pending vault to 409.
func TestKeysOnThePlainAddressRefuseWhenUnsure(t *testing.T) {
	keyBody := map[string]any{
		"compartmentId": otherCompartment, "displayName": "k",
		"keyShape": map[string]any{"algorithm": "AES", "length": 32},
	}
	list := "/20180608/keys?compartmentId=" + otherCompartment

	t.Run("sole vault in another compartment", func(t *testing.T) {
		f := newFixture(t)
		vaultID := f.newVault()

		w := f.do(http.MethodPost, "/20180608/keys", keyBody)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, vaultID, decode(t, w)["vaultId"])
	})

	t.Run("sole vault pending deletion", func(t *testing.T) {
		f := newFixture(t)
		vaultID := f.newVault()
		keyID := f.newKey(vaultID)

		scheduled := f.do(http.MethodPost, "/20180608/vaults/"+vaultID+"/actions/scheduleDeletion", nil)
		require.Equal(t, http.StatusOK, scheduled.Code, scheduled.Body.String())

		created := f.do(http.MethodPost, "/20180608/keys", keyBody)
		assert.Equal(t, http.StatusConflict, created.Code, created.Body.String())
		assert.Equal(t, "IncorrectState", decode(t, created)["code"])

		explicit := f.do(http.MethodPost, "/20180608/keys?vaultId="+vaultID, keyBody)
		assert.Equal(t, http.StatusConflict, explicit.Code, explicit.Body.String())

		listed := f.do(http.MethodGet, "/20180608/keys?compartmentId="+compartment, nil)
		require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
		require.Len(t, decodeList(t, listed), 1)
		assert.Equal(t, keyID, decodeList(t, listed)[0]["id"])
	})

	t.Run("pending and active vaults", func(t *testing.T) {
		f := newFixture(t)
		retired := f.newVault()
		f.newVault()

		scheduled := f.do(http.MethodPost, "/20180608/vaults/"+retired+"/actions/scheduleDeletion", nil)
		require.Equal(t, http.StatusOK, scheduled.Code, scheduled.Body.String())

		created := f.do(http.MethodPost, "/20180608/keys", keyBody)
		require.Equal(t, http.StatusBadRequest, created.Code, created.Body.String())
		assert.Contains(t, decode(t, created)["message"], "--oci-kms-endpoint-domain")

		listed := f.do(http.MethodGet, list, nil)
		assert.Equal(t, http.StatusBadRequest, listed.Code, listed.Body.String())
	})
}

func TestCreatesAndMovesRequireAnExistingCompartment(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "s", "v")

	f.handler.SetCompartmentChecker(func(_ context.Context, id string) error {
		if id == compartment {
			return nil
		}

		return cerrors.New(cerrors.NotFound, "no such compartment")
	})

	const missing = "ocid1.compartment.oc1..doesnotexist"

	tests := []struct {
		name, target string
		body         map[string]any
	}{
		{"create vault", "/20180608/vaults", map[string]any{"compartmentId": missing, "displayName": "v"}},
		{"create key", "/20180608/keys?vaultId=" + vaultID, map[string]any{
			"compartmentId": missing, "displayName": "k",
			"keyShape": map[string]any{"algorithm": "AES", "length": 32},
		}},
		{"create secret", "/20180608/secrets", map[string]any{
			"compartmentId": missing, "vaultId": vaultID, "keyId": keyID, "secretName": "x",
			"secretContent": map[string]any{"contentType": "BASE64", "content": "dg=="},
		}},
		{"move vault", "/20180608/vaults/" + vaultID + "/actions/changeCompartment",
			map[string]any{"compartmentId": missing}},
		{"move key", "/20180608/keys/" + keyID + "/actions/changeCompartment",
			map[string]any{"compartmentId": missing}},
		{"move secret", "/20180608/secrets/" + secretID + "/actions/changeCompartment",
			map[string]any{"compartmentId": missing}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := f.do(http.MethodPost, tc.target, tc.body)
			assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		})
	}
}

// UpdateSecretDetails has no keyId; a secret's key is fixed at creation.
func TestUpdateSecretRefusesKeyID(t *testing.T) {
	f := newFixture(t)
	vaultID := f.newVault()
	keyID := f.newKey(vaultID)
	secretID := f.newSecret(vaultID, keyID, "fixed-key", "v")

	w := f.do(http.MethodPut, "/20180608/secrets/"+secretID, map[string]any{"keyId": keyID})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// TestChangeVaultCompartmentWithoutARegistry: a server assembled without the operations
// registry still serves the call, with no work request to poll.
func TestChangeVaultCompartmentWithoutARegistry(t *testing.T) {
	f := newFixture(t)
	f.handler = ocivault.New(f.mock)

	v, err := f.mock.CreateVault(t.Context(), &secretsdriver.OCIVaultSpec{DisplayName: "v", CompartmentID: compartment})
	require.NoError(t, err)

	w := f.do(http.MethodPost, "/20180608/vaults/"+v.ID+"/actions/changeCompartment", map[string]any{"compartmentId": "c"})
	assert.Less(t, w.Code, http.StatusBadRequest, w.Body.String())
	assert.Empty(t, w.Header().Get(ocirest.HeaderWorkRequestID))
}
