package keyvault_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func newDataPlane(t *testing.T) (*httptest.Server, string) {
	t.Helper()

	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{KeyVault: cloudemu.NewAzure().KeyVault}))
	t.Cleanup(ts.Close)

	return ts, ts.URL + "/default"
}

func checkName(t *testing.T, ts *httptest.Server, name string) map[string]any {
	t.Helper()

	u := ts.URL + "/subscriptions/" + vaultSub + "/providers/Microsoft.KeyVault/checkNameAvailability?api-version=" + vaultAPIVer
	status, body := doJSON(t, http.MethodPost, u, map[string]any{"name": name, "type": "Microsoft.KeyVault/vaults"})
	require.Equal(t, http.StatusOK, status)

	return body
}

func TestCheckNameAvailabilityWire(t *testing.T) {
	ts := newVaultServer(t)

	assert.Equal(t, true, checkName(t, ts, "brand-new")["nameAvailable"])

	bad := checkName(t, ts, "1-bad")
	assert.Equal(t, false, bad["nameAvailable"])
	assert.Equal(t, "AccountNameInvalid", bad["reason"])
	assert.NotEmpty(t, bad["message"])

	body := map[string]any{
		"location":   "eastus",
		"properties": map[string]any{"tenantId": "t", "sku": map[string]any{"family": "A", "name": "standard"}},
	}
	status, _ := doJSON(t, http.MethodPut, vaultURL(ts.URL, vaultSub, vaultRG, "taken-kv"), body)
	require.Equal(t, http.StatusCreated, status)

	taken := checkName(t, ts, "taken-kv")
	assert.Equal(t, false, taken["nameAvailable"])
	assert.Equal(t, "AlreadyExists", taken["reason"])

	status, _ = doJSON(t, http.MethodDelete, vaultURL(ts.URL, vaultSub, vaultRG, "taken-kv"), nil)
	require.Equal(t, http.StatusOK, status)

	soft := checkName(t, ts, "taken-kv")
	assert.Equal(t, false, soft["nameAvailable"], "a soft-deleted name is not reusable")
	assert.Equal(t, "AlreadyExists", soft["reason"])

	u := ts.URL + "/subscriptions/" + vaultSub + "/providers/Microsoft.KeyVault/checkNameAvailability?api-version=" + vaultAPIVer
	status, _ = doJSON(t, http.MethodGet, u, nil)
	assert.Equal(t, http.StatusMethodNotAllowed, status)
}

func TestVaultPutWithoutTenantIDRejected(t *testing.T) {
	ts := newVaultServer(t)

	body := map[string]any{"location": "eastus", "properties": map[string]any{"sku": map[string]any{"family": "A", "name": "standard"}}}

	status, resp := doJSON(t, http.MethodPut, vaultURL(ts.URL, vaultSub, vaultRG, "no-tenant"), body)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, resp["error"].(map[string]any)["message"], "tenantId")

	status, _ = doJSON(t, http.MethodGet, vaultURL(ts.URL, vaultSub, vaultRG, "no-tenant"), nil)
	assert.Equal(t, http.StatusNotFound, status)
}

func TestSoftDeletedVaultNameConflictsUntilRecovered(t *testing.T) {
	ts := newVaultServer(t)

	props := map[string]any{"tenantId": "t", "sku": map[string]any{"family": "A", "name": "standard"}}
	put := func(p map[string]any) int {
		status, _ := doJSON(t, http.MethodPut, vaultURL(ts.URL, vaultSub, vaultRG, "sd-kv"), map[string]any{"location": "eastus", "properties": p})
		return status
	}

	require.Equal(t, http.StatusCreated, put(props))
	status, _ := doJSON(t, http.MethodDelete, vaultURL(ts.URL, vaultSub, vaultRG, "sd-kv"), nil)
	require.Equal(t, http.StatusOK, status)

	assert.Equal(t, http.StatusConflict, put(props))

	props["createMode"] = "recover"
	assert.Equal(t, http.StatusCreated, put(props))
}

func TestKeyBackupRestoreSDK(t *testing.T) {
	client := newKeysClient(t)
	ctx := context.Background()

	created, err := client.CreateKey(ctx, "bk", azkeys.CreateKeyParameters{Kty: to.Ptr(azkeys.KeyTypeRSA)}, nil)
	require.NoError(t, err)

	_, err = client.RotateKey(ctx, "bk", nil)
	require.NoError(t, err)

	backup, err := client.BackupKey(ctx, "bk", nil)
	require.NoError(t, err)
	require.NotEmpty(t, backup.Value)

	_, err = client.RestoreKey(ctx, azkeys.RestoreKeyParameters{KeyBackup: backup.Value}, nil)
	require.Error(t, err, "restoring over an existing key conflicts")
	assert.Contains(t, err.Error(), "409")

	_, err = client.DeleteKey(ctx, "bk", nil)
	require.NoError(t, err)
	_, err = client.PurgeDeletedKey(ctx, "bk", nil)
	require.NoError(t, err)

	restored, err := client.RestoreKey(ctx, azkeys.RestoreKeyParameters{KeyBackup: backup.Value}, nil)
	require.NoError(t, err)
	assert.Equal(t, "bk", restored.Key.KID.Name())

	versions := 0
	pager := client.NewListKeyPropertiesVersionsPager("bk", nil)

	var seen []string

	for pager.More() {
		page, pErr := pager.NextPage(ctx)
		require.NoError(t, pErr)

		for _, v := range page.Value {
			versions++

			seen = append(seen, v.KID.Version())
		}
	}

	assert.Equal(t, 2, versions)
	assert.Contains(t, seen, created.Key.KID.Version())

	_, err = client.BackupKey(ctx, "missing", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "404")

	_, err = client.RestoreKey(ctx, azkeys.RestoreKeyParameters{KeyBackup: []byte("garbage")}, nil)
	require.Error(t, err)

	// A well-formed but hand-made blob (no key material) is not a backup.
	forged := []byte(`{"name":"zz","versions":[{"versionId":"1","kty":"RSA","created":"2026-01-01T00:00:00Z"}]}`)
	_, err = client.RestoreKey(ctx, azkeys.RestoreKeyParameters{KeyBackup: forged}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "400")
}

func TestInvalidObjectNameRejected(t *testing.T) {
	ts, base := newDataPlane(t)
	client := ts.Client()

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPut, "/secrets/bad_name", `{"value":"x"}`},
		{http.MethodPost, "/keys/bad.name/create", `{"kty":"RSA"}`},
		{http.MethodPost, "/certificates/bad_name/create", selfSignedPolicy},
	} {
		status, _, raw := certRoundTrip(t, client, tc.method, base+tc.path, tc.body)
		assert.Equal(t, http.StatusBadRequest, status, tc.path)
		assert.Contains(t, string(raw), "BadParameter")
		assert.Contains(t, string(raw), "invalid name")
	}
}

func TestSignWrongDigestLengthRejected(t *testing.T) {
	ts, base := newDataPlane(t)
	client := ts.Client()

	status, _, raw := certRoundTrip(t, client, http.MethodPost, base+"/keys/sigk/create", `{"kty":"RSA","key_size":2048}`)
	require.Equal(t, http.StatusOK, status, string(raw))

	// "AAAAAAA" base64url-decodes to 5 bytes, not the 32 bytes required by RS256.
	status, _, raw = certRoundTrip(t, client, http.MethodPost, base+"/keys/sigk/sign?api-version=7.5", `{"alg":"RS256","value":"AAAAAAA"}`)
	assert.Equal(t, http.StatusBadRequest, status, string(raw))
	assert.Contains(t, string(raw), "BadParameter")
	assert.Contains(t, string(raw), "digest length")
}

func TestSecretVersionIs32Hex(t *testing.T) {
	ts, base := newDataPlane(t)

	status, _, raw := certRoundTrip(t, ts.Client(), http.MethodPut, base+"/secrets/s", `{"value":"x"}`)
	require.Equal(t, http.StatusOK, status)

	id := decodeCert(t, raw)["id"].(string)
	version := id[strings.LastIndex(id, "/")+1:]
	assert.Regexp(t, `^[0-9a-f]{32}$`, version)
}

// listAll walks a list endpoint following nextLink, returning each page's size.
func listAll(t *testing.T, ts *httptest.Server, first string) (pages []int, total int) {
	t.Helper()

	next := first
	for next != "" {
		status, _, raw := certRoundTrip(t, ts.Client(), http.MethodGet, next, "")
		require.Equal(t, http.StatusOK, status, string(raw))

		var page struct {
			Value    []json.RawMessage `json:"value"`
			NextLink *string           `json:"nextLink"`
		}
		require.NoError(t, json.Unmarshal(raw, &page))

		pages = append(pages, len(page.Value))
		total += len(page.Value)
		next = ""

		if page.NextLink != nil {
			next = *page.NextLink
		}

		require.LessOrEqual(t, len(pages), 20, "paging did not terminate")
	}

	return pages, total
}

func TestListMaxResultsPaging(t *testing.T) {
	ts, base := newDataPlane(t)
	client := ts.Client()

	for i := 0; i < 5; i++ {
		n := strconv.Itoa(i)

		status, _, _ := certRoundTrip(t, client, http.MethodPut, base+"/secrets/s"+n, `{"value":"x"}`)
		require.Equal(t, http.StatusOK, status)
		status, _, _ = certRoundTrip(t, client, http.MethodPost, base+"/keys/k"+n+"/create", `{"kty":"EC","crv":"P-256"}`)
		require.Equal(t, http.StatusOK, status)
	}

	// Five versions of one secret.
	for i := 0; i < 4; i++ {
		certRoundTrip(t, client, http.MethodPut, base+"/secrets/s0", `{"value":"y"}`)
	}

	for i := 0; i < 3; i++ {
		certRoundTrip(t, client, http.MethodPost, base+"/certificates/c"+strconv.Itoa(i)+"/create", selfSignedPolicy)
		certRoundTrip(t, client, http.MethodDelete, base+"/secrets/s"+strconv.Itoa(i+2), "")
	}

	pages, total := listAll(t, ts, base+"/secrets?api-version=7.5&maxresults=2")
	assert.Equal(t, 2+3, total, "2 plain + 3 cert-managed secrets live; 3 deleted")
	assert.Equal(t, 2, pages[0])

	pages, total = listAll(t, ts, base+"/secrets/s0/versions?api-version=7.5&maxresults=2")
	assert.Equal(t, 5, total)
	assert.Equal(t, []int{2, 2, 1}, pages)

	pages, total = listAll(t, ts, base+"/keys?maxresults=3")
	assert.Equal(t, 5+3, total)
	assert.Equal(t, 3, pages[0])

	pages, total = listAll(t, ts, base+"/deletedsecrets?maxresults=1")
	assert.Equal(t, 3, total)
	assert.Equal(t, []int{1, 1, 1}, pages)

	pages, total = listAll(t, ts, base+"/certificates?maxresults=2")
	assert.Equal(t, 3, total)
	assert.Equal(t, []int{2, 1}, pages)

	// No maxresults, or a bad one, returns everything with a null nextLink.
	for _, q := range []string{"", "?maxresults=0", "?maxresults=abc", "?maxresults=100"} {
		pages, total = listAll(t, ts, base+"/secrets"+q)
		assert.Equal(t, []int{total}, pages, q)
	}

	// A $skiptoken the server never issued is rejected.
	for _, tok := range []string{"%25bad", "LTE", "YWJj"} { // garbage, "-1", "abc"
		status, _, raw := certRoundTrip(t, ts.Client(), http.MethodGet, base+"/secrets?maxresults=2&%24skiptoken="+tok, "")
		assert.Equal(t, http.StatusBadRequest, status, tok)
		assert.Contains(t, string(raw), "BadParameter")
	}

	// A token past the end (the list shrank between pages) is an empty last page.
	pages, _ = listAll(t, ts, base+"/secrets?maxresults=2&%24skiptoken=OTk5") // "999"
	assert.Equal(t, []int{0}, pages)

	// Other query parameters ride along into nextLink.
	_, _, raw := certRoundTrip(t, ts.Client(), http.MethodGet, base+"/secrets?api-version=7.5&maxresults=2&custom=1", "")
	assert.Contains(t, string(raw), "custom=1")
}

func TestCertificateDeleteCascadesWire(t *testing.T) {
	ts, base := newDataPlane(t)
	client := ts.Client()

	status, _, raw := certRoundTrip(t, client, http.MethodPost, base+"/certificates/casc/create", selfSignedPolicy)
	require.Equal(t, http.StatusAccepted, status, string(raw))

	for _, p := range []string{"/secrets/casc", "/keys/casc"} {
		status, _, _ = certRoundTrip(t, client, http.MethodGet, base+p, "")
		require.Equal(t, http.StatusOK, status, p)
	}

	status, _, _ = certRoundTrip(t, client, http.MethodDelete, base+"/certificates/casc", "")
	require.Equal(t, http.StatusOK, status)

	for _, p := range []string{"/secrets/casc", "/keys/casc"} {
		status, _, _ = certRoundTrip(t, client, http.MethodGet, base+p, "")
		assert.Equal(t, http.StatusNotFound, status, p)
	}

	for _, p := range []string{"/deletedsecrets/casc", "/deletedkeys/casc"} {
		status, _, _ = certRoundTrip(t, client, http.MethodGet, base+p, "")
		assert.Equal(t, http.StatusOK, status, p)
	}

	status, _, _ = certRoundTrip(t, client, http.MethodPost, base+"/deletedcertificates/casc/recover", "")
	require.Equal(t, http.StatusOK, status)

	for _, p := range []string{"/secrets/casc", "/keys/casc"} {
		status, _, _ = certRoundTrip(t, client, http.MethodGet, base+p, "")
		assert.Equal(t, http.StatusOK, status, p)
	}
}

func TestCertificateIssuersWire(t *testing.T) {
	ts, base := newDataPlane(t)
	client := ts.Client()

	status, _, raw := certRoundTrip(t, client, http.MethodGet, base+"/certificates/issuers/nope", "")
	assert.Equal(t, http.StatusNotFound, status)
	assert.Contains(t, string(raw), "CertificateIssuerNotFound")

	issuer := `{"provider":"Test","credentials":{"account_id":"acct","pwd":"secret"},` +
		`"org_details":{"id":"org","admin_details":[{"first_name":"A","last_name":"B","email_address":"a@b.c","phone":"1"}]},` +
		`"attributes":{"enabled":true}}`

	status, _, raw = certRoundTrip(t, client, http.MethodPut, base+"/certificates/issuers/myiss", issuer)
	require.Equal(t, http.StatusOK, status, string(raw))
	assert.NotContains(t, string(raw), "secret", "the issuer password is never returned")

	got := decodeCert(t, raw)
	assert.True(t, strings.HasSuffix(got["id"].(string), "/certificates/issuers/myiss"))
	assert.Equal(t, "Test", got["provider"])
	assert.Equal(t, "acct", got["credentials"].(map[string]any)["account_id"])

	org := got["org_details"].(map[string]any)
	assert.Equal(t, "org", org["id"])
	assert.Equal(t, "a@b.c", org["admin_details"].([]any)[0].(map[string]any)["email_address"])

	status, _, raw = certRoundTrip(t, client, http.MethodPatch, base+"/certificates/issuers/myiss", `{"provider":"DigiCert"}`)
	require.Equal(t, http.StatusOK, status, string(raw))
	patched := decodeCert(t, raw)
	assert.Equal(t, "DigiCert", patched["provider"])
	assert.Equal(t, "acct", patched["credentials"].(map[string]any)["account_id"], "patch keeps untouched fields")

	status, _, raw = certRoundTrip(t, client, http.MethodGet, base+"/certificates/issuers", "")
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, string(raw), "myiss")

	status, _, raw = certRoundTrip(t, client, http.MethodPut, base+"/certificates/issuers/noprov", `{}`)
	assert.Equal(t, http.StatusBadRequest, status, string(raw))

	// issuers is not a certificate name: a cert lookup 404s as a cert, not as an issuer.
	status, _, _ = certRoundTrip(t, client, http.MethodDelete, base+"/certificates/issuers/myiss", "")
	require.Equal(t, http.StatusOK, status)

	status, _, _ = certRoundTrip(t, client, http.MethodGet, base+"/certificates/issuers/myiss", "")
	assert.Equal(t, http.StatusNotFound, status)

	status, _, _ = certRoundTrip(t, client, http.MethodPost, base+"/certificates/issuers/x", "")
	assert.Equal(t, http.StatusMethodNotAllowed, status)
}

func TestCertificateContactsWire(t *testing.T) {
	ts, base := newDataPlane(t)
	client := ts.Client()

	status, _, raw := certRoundTrip(t, client, http.MethodGet, base+"/certificates/contacts", "")
	assert.Equal(t, http.StatusNotFound, status)
	assert.Contains(t, string(raw), "ContactsNotFound")

	status, _, raw = certRoundTrip(t, client, http.MethodPut, base+"/certificates/contacts",
		`{"contacts":[{"email":"a@b.c","name":"A","phone":"1"}]}`)
	require.Equal(t, http.StatusOK, status, string(raw))

	got := decodeCert(t, raw)
	assert.True(t, strings.HasSuffix(got["id"].(string), "/certificates/contacts"))
	assert.Len(t, got["contacts"], 1)

	status, _, raw = certRoundTrip(t, client, http.MethodGet, base+"/certificates/contacts", "")
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, string(raw), "a@b.c")

	status, _, _ = certRoundTrip(t, client, http.MethodDelete, base+"/certificates/contacts", "")
	require.Equal(t, http.StatusOK, status)

	status, _, _ = certRoundTrip(t, client, http.MethodGet, base+"/certificates/contacts", "")
	assert.Equal(t, http.StatusNotFound, status)

	status, _, _ = certRoundTrip(t, client, http.MethodPost, base+"/certificates/contacts", "")
	assert.Equal(t, http.StatusMethodNotAllowed, status)
}

func TestCheckMhsmNameAvailabilityWire(t *testing.T) {
	ts := newVaultServer(t)
	u := ts.URL + "/subscriptions/" + vaultSub + "/providers/Microsoft.KeyVault/checkMhsmNameAvailability?api-version=" + vaultAPIVer

	status, body := doJSON(t, http.MethodPost, u, map[string]any{"name": "my-hsm", "type": "Microsoft.KeyVault/managedHSMs"})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, true, body["nameAvailable"])

	status, body = doJSON(t, http.MethodPost, u, map[string]any{"name": "x", "type": "Microsoft.KeyVault/managedHSMs"})
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, false, body["nameAvailable"])
	assert.Equal(t, "AccountNameInvalid", body["reason"])
}
