package iam_test

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	gcpiam "github.com/stackshy/cloudemu/v2/providers/gcp/iam"
	oauthprov "github.com/stackshy/cloudemu/v2/providers/gcp/oauth"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"github.com/stackshy/cloudemu/v2/server/gcp/iam"
	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	iamv1 "google.golang.org/api/iam/v1"
	"google.golang.org/api/iamcredentials/v1"
	"google.golang.org/api/option"
)

func newSA(t *testing.T, svc *iamv1.Service, id string) *iamv1.ServiceAccount {
	t.Helper()

	sa, err := svc.Projects.ServiceAccounts.Create("projects/"+testProject, &iamv1.CreateServiceAccountRequest{
		AccountId:      id,
		ServiceAccount: &iamv1.ServiceAccount{DisplayName: "disp", Description: "desc"},
	}).Do()
	if err != nil {
		t.Fatalf("create %s: %v", id, err)
	}

	return sa
}

func TestServiceAccountIDValidation(t *testing.T) {
	svc := newSDKService(t)

	for _, id := range []string{"x", "short", "Bad_ID!!", "1starts-digit", "ends-with-dash-", "UPPERCASE1",
		"this-account-id-is-way-too-long-to-be-valid"} {
		_, err := svc.Projects.ServiceAccounts.Create("projects/"+testProject,
			&iamv1.CreateServiceAccountRequest{AccountId: id}).Do()
		requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

		if _, gerr := svc.Projects.ServiceAccounts.Get(
			"projects/" + testProject + "/serviceAccounts/" + id + "@" + testProject + ".iam.gserviceaccount.com").Do(); gerr == nil {
			t.Errorf("invalid id %q was stored", id)
		}
	}

	for _, id := range []string{"abcdef", "a-b-c-d", "a23456789012345678901234567890"} {
		newSA(t, svc, id)
	}
}

func TestServiceAccountEtagChangesOnPatch(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "etag-sa")

	patched, err := svc.Projects.ServiceAccounts.Patch(sa.Name, &iamv1.PatchServiceAccountRequest{
		ServiceAccount: &iamv1.ServiceAccount{Description: "new"},
		UpdateMask:     "description",
	}).Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	if patched.Etag == sa.Etag || patched.DisplayName != "disp" || patched.Description != "new" {
		t.Fatalf("patched = %+v, created etag %s", patched, sa.Etag)
	}

	got, err := svc.Projects.ServiceAccounts.Get(sa.Name).Do()
	if err != nil || got.Etag != patched.Etag {
		t.Fatalf("get etag %v, want %s (err %v)", got, patched.Etag, err)
	}
}

func TestServiceAccountWildcardProject(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "wild-sa")

	got, err := svc.Projects.ServiceAccounts.Get("projects/-/serviceAccounts/" + sa.Email).Do()
	if err != nil {
		t.Fatalf("get via wildcard: %v", err)
	}

	if got.ProjectId != testProject || got.Name != sa.Name {
		t.Fatalf("wildcard get = project %q name %q, want %q / %q", got.ProjectId, got.Name, testProject, sa.Name)
	}

	_, err = svc.Projects.ServiceAccounts.Get("projects/-/serviceAccounts/ghost-sa@" + testProject + ".iam.gserviceaccount.com").Do()
	requireAPIError(t, err, http.StatusForbidden, "PERMISSION_DENIED")

	_, err = svc.Projects.ServiceAccounts.Get("projects/p-other/serviceAccounts/" + sa.Email).Do()
	requireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	_, err = svc.Projects.ServiceAccounts.Delete("projects/p-other/serviceAccounts/" + sa.Email).Do()
	requireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	keys, err := svc.Projects.ServiceAccounts.Keys.Create("projects/-/serviceAccounts/"+sa.Email,
		&iamv1.CreateServiceAccountKeyRequest{}).Do()
	if err != nil || len(keys.Name) == 0 {
		t.Fatalf("key create via wildcard: %v", err)
	}

	if want := "projects/" + testProject + "/serviceAccounts/" + sa.Email + "/keys/"; keys.Name[:len(want)] != want {
		t.Fatalf("key name %q does not echo the real project", keys.Name)
	}
}

func TestServiceAccountPolicyBlindWriteAndEtagAbort(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "policy-sa")

	set := func(p *iamv1.Policy) (*iamv1.Policy, error) {
		return svc.Projects.ServiceAccounts.SetIamPolicy(sa.Name, &iamv1.SetIamPolicyRequest{Policy: p}).Do()
	}

	first, err := set(&iamv1.Policy{Bindings: []*iamv1.Binding{{Role: "roles/viewer", Members: []string{"user:a@x.com"}}}})
	if err != nil {
		t.Fatalf("first set: %v", err)
	}

	blind, err := set(&iamv1.Policy{Bindings: []*iamv1.Binding{{Role: "roles/editor", Members: []string{"user:b@x.com"}}}})
	if err != nil {
		t.Fatalf("blind write after a prior set must be accepted: %v", err)
	}

	if blind.Etag == first.Etag {
		t.Fatalf("etag did not change on write: %s", blind.Etag)
	}

	_, err = set(&iamv1.Policy{Etag: first.Etag, Bindings: blind.Bindings})
	requireAPIError(t, err, http.StatusConflict, "ABORTED")

	if _, err = set(&iamv1.Policy{Etag: blind.Etag, Bindings: blind.Bindings}); err != nil {
		t.Fatalf("set with current etag: %v", err)
	}
}

func TestTestIamPermissionsResolvesPredefinedRole(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "perm-sa")

	if _, err := svc.Projects.ServiceAccounts.SetIamPolicy(sa.Name, &iamv1.SetIamPolicyRequest{Policy: &iamv1.Policy{
		Bindings: []*iamv1.Binding{{Role: "roles/iam.serviceAccountUser", Members: []string{"user:a@x.com"}}},
	}}).Do(); err != nil {
		t.Fatalf("set: %v", err)
	}

	got, err := svc.Projects.ServiceAccounts.TestIamPermissions(sa.Name, &iamv1.TestIamPermissionsRequest{
		Permissions: []string{"iam.serviceAccounts.actAs", "iam.serviceAccounts.delete"},
	}).Do()
	if err != nil {
		t.Fatalf("test: %v", err)
	}

	if len(got.Permissions) != 1 || got.Permissions[0] != "iam.serviceAccounts.actAs" {
		t.Fatalf("held = %v, want only actAs", got.Permissions)
	}
}

func TestUndeleteKeepsTombstoneWhenRestoreFails(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "undo-sa")

	if _, err := svc.Projects.ServiceAccounts.Disable(sa.Name, &iamv1.DisableServiceAccountRequest{}).Do(); err != nil {
		t.Fatalf("disable: %v", err)
	}

	if _, err := svc.Projects.ServiceAccounts.Delete(sa.Name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// Re-creating the same id makes the restore collide.
	newSA(t, svc, "undo-sa")

	if _, err := svc.Projects.ServiceAccounts.Undelete(sa.Name, &iamv1.UndeleteServiceAccountRequest{}).Do(); err == nil {
		t.Fatal("undelete over a live account succeeded")
	}

	live, err := svc.Projects.ServiceAccounts.Get(sa.Name).Do()
	if err != nil || live.Disabled {
		t.Fatalf("failed undelete must not disable the live account: %+v, err %v", live, err)
	}

	if _, err = svc.Projects.ServiceAccounts.Delete(sa.Name).Do(); err != nil {
		t.Fatalf("delete again: %v", err)
	}

	restored, err := svc.Projects.ServiceAccounts.Undelete(sa.Name, &iamv1.UndeleteServiceAccountRequest{}).Do()
	if err != nil || restored.RestoredAccount == nil {
		t.Fatalf("undelete after the failed attempt: %v", err)
	}
}

func TestUndeleteWindowExpiresAfterRetention(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject, "p-other"), config.WithClock(clock))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: cloud.IAM, ResourceIAM: cloud.ResourceIAM, Clock: clock}))

	t.Cleanup(ts.Close)

	svc, err := iamv1.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	young := newSA(t, svc, "young-sa")
	old := newSA(t, svc, "old-sa")

	if _, err = svc.Projects.ServiceAccounts.Delete(old.Name).Do(); err != nil {
		t.Fatal(err)
	}

	clock.Advance(29 * 24 * time.Hour)

	if _, err = svc.Projects.ServiceAccounts.Delete(young.Name).Do(); err != nil {
		t.Fatal(err)
	}

	clock.Advance(2 * 24 * time.Hour)

	_, err = svc.Projects.ServiceAccounts.Undelete(old.Name, &iamv1.UndeleteServiceAccountRequest{}).Do()
	requireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	if _, err = svc.Projects.ServiceAccounts.Undelete(young.Name, &iamv1.UndeleteServiceAccountRequest{}).Do(); err != nil {
		t.Fatalf("a 2 day old tombstone must still restore: %v", err)
	}
}

// signEnv is one emulator reached through both Google clients that can sign.
type signEnv struct {
	t     *testing.T
	ts    *httptest.Server
	clock *config.FakeClock
	iam   *iamv1.Service
	creds *iamcredentials.Service
}

func newSignEnv(t *testing.T) *signEnv {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject, "p-other"), config.WithClock(clock))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: cloud.IAM, ResourceIAM: cloud.ResourceIAM, Clock: clock}))
	t.Cleanup(ts.Close)

	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication()}

	iamSvc, err := iamv1.NewService(context.Background(), opts...)
	if err != nil {
		t.Fatal(err)
	}

	creds, err := iamcredentials.NewService(context.Background(), opts...)
	if err != nil {
		t.Fatal(err)
	}

	return &signEnv{t: t, ts: ts, clock: clock, iam: iamSvc, creds: creds}
}

// getJSON decodes a GET answer and returns its status code.
func (e *signEnv) getJSON(path string, out any) int {
	e.t.Helper()

	resp, err := e.ts.Client().Get(e.ts.URL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		e.t.Fatalf("GET %s: %v", path, err)
	}

	return resp.StatusCode
}

// x509Keys fetches the published certificates of an account as public keys.
func (e *signEnv) x509Keys(email string) map[string]*rsa.PublicKey {
	e.t.Helper()

	var certs map[string]string
	if code := e.getJSON("/service_accounts/v1/metadata/x509/"+email, &certs); code != http.StatusOK {
		e.t.Fatalf("x509 endpoint = %d", code)
	}

	out := make(map[string]*rsa.PublicKey, len(certs))

	for kid, text := range certs {
		block, _ := pem.Decode([]byte(text))
		if block == nil {
			e.t.Fatalf("key %s is not PEM", kid)
		}

		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			e.t.Fatal(err)
		}

		out[kid] = cert.PublicKey.(*rsa.PublicKey)
	}

	return out
}

func verifyRS256(t *testing.T, pub *rsa.PublicKey, data, sig []byte) {
	t.Helper()

	if pub == nil {
		t.Fatal("the signing key is not published")
	}

	sum := sha256.Sum256(data)
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
}

func wildcardName(sa *iamv1.ServiceAccount) string { return "projects/-/serviceAccounts/" + sa.Email }

func TestSignBlobVerifiesAgainstPublishedKey(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "blob-signer")
	data := []byte("hello \xff\xfe blob")

	got, err := env.creds.Projects.ServiceAccounts.SignBlob(wildcardName(sa), &iamcredentials.SignBlobRequest{
		Payload: base64.StdEncoding.EncodeToString(data),
	}).Do()
	if err != nil {
		t.Fatalf("iamcredentials signBlob: %v", err)
	}

	sig, err := base64.StdEncoding.DecodeString(got.SignedBlob)
	if err != nil {
		t.Fatal(err)
	}

	verifyRS256(t, env.x509Keys(sa.Email)[got.KeyId], data, sig)

	// The deprecated iam.googleapis.com method has other field names and signs
	// with the same key.
	old, err := env.iam.Projects.ServiceAccounts.SignBlob(sa.Name, &iamv1.SignBlobRequest{
		BytesToSign: base64.StdEncoding.EncodeToString(data),
	}).Do()
	if err != nil {
		t.Fatalf("iam signBlob: %v", err)
	}

	if old.KeyId != got.KeyId || old.Signature != got.SignedBlob {
		t.Fatalf("iam v1 answered key %s, iamcredentials key %s", old.KeyId, got.KeyId)
	}
}

func TestSignJwtVerifiesAgainstPublishedKeys(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "jwt-signer")
	payload := fmt.Sprintf(`{"sub": "user@example.com",  "exp": %d}`, env.clock.Now().Add(time.Hour).Unix())

	got, err := env.creds.Projects.ServiceAccounts.SignJwt(wildcardName(sa), &iamcredentials.SignJwtRequest{Payload: payload}).Do()
	if err != nil {
		t.Fatalf("signJwt: %v", err)
	}

	parts := strings.Split(got.SignedJwt, ".")
	if len(parts) != 3 {
		t.Fatalf("not a compact JWT: %s", got.SignedJwt)
	}

	head, _ := base64.RawURLEncoding.DecodeString(parts[0])

	var hdr struct{ Alg, Kid, Typ string }
	if err := json.Unmarshal(head, &hdr); err != nil {
		t.Fatal(err)
	}

	if hdr.Alg != "RS256" || hdr.Typ != "JWT" || hdr.Kid != got.KeyId {
		t.Fatalf("header = %+v, want RS256/JWT with kid %s", hdr, got.KeyId)
	}

	if claims, _ := base64.RawURLEncoding.DecodeString(parts[1]); string(claims) != payload {
		t.Fatalf("payload changed: %s", claims)
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}

	signed := []byte(parts[0] + "." + parts[1])
	verifyRS256(t, env.x509Keys(sa.Email)[got.KeyId], signed, sig)

	var jwks struct {
		Keys []struct{ Kid, N, E, Kty, Alg, Use string }
	}
	for _, path := range []string{"/service_accounts/v1/jwk/", "/service_accounts/v1/metadata/jwk/", "/robot/v1/metadata/jwk/"} {
		if code := env.getJSON(path+sa.Email, &jwks); code != http.StatusOK || len(jwks.Keys) != 1 {
			t.Fatalf("%s = %d %+v", path, code, jwks)
		}

		k := jwks.Keys[0]
		if k.Kid != got.KeyId || k.Kty != "RSA" || k.Alg != "RS256" || k.Use != "sig" {
			t.Fatalf("%s jwk = %+v", path, k)
		}

		verifyRS256(t, publicKeyFrom(t, base64.RawURLEncoding, k.N, k.E), signed, sig)
	}

	var raw struct {
		KeyValues []struct{ Algorithm, KeyID, Modulus, Exponent string } `json:"keyvalues"`
	}
	if code := env.getJSON("/service_accounts/v1/metadata/raw/"+sa.Email, &raw); code != http.StatusOK || len(raw.KeyValues) != 1 {
		t.Fatalf("raw = %d %+v", code, raw)
	}

	if k := raw.KeyValues[0]; k.KeyID != got.KeyId || k.Algorithm != "RSA" {
		t.Fatalf("raw key = %+v", k)
	}

	verifyRS256(t, publicKeyFrom(t, base64.StdEncoding, raw.KeyValues[0].Modulus, raw.KeyValues[0].Exponent), signed, sig)
}

func publicKeyFrom(t *testing.T, enc *base64.Encoding, n, e string) *rsa.PublicKey {
	t.Helper()

	nb, nerr := enc.DecodeString(n)
	eb, eerr := enc.DecodeString(e)

	if nerr != nil || eerr != nil {
		t.Fatalf("bad key encoding: %v %v", nerr, eerr)
	}

	return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: int(new(big.Int).SetBytes(eb).Int64())}
}

func TestSignJwtPayloadValidation(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "jwt-limits")
	now := env.clock.Now()
	exp := func(d time.Duration) string { return fmt.Sprintf(`{"exp":%d}`, now.Add(d).Unix()) }

	for name, tc := range map[string]struct {
		payload string
		ok      bool
	}{
		"no exp":          {`{"sub":"a"}`, true},
		"exp now":         {exp(0), true},
		"exp 12h":         {exp(12 * time.Hour), true},
		"exp past 12h":    {exp(12*time.Hour + time.Second), false},
		"exp in the past": {exp(-time.Second), false},
		"exp string":      {`{"exp":"1767229200"}`, false},
		"exp fraction":    {`{"exp":1767229200.5}`, false},
		"exp null":        {`{"exp":null}`, false},
		"not json":        {`hello`, false},
		"array":           {`[]`, false},
		"null":            {`null`, false},
		"empty":           {``, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := env.creds.Projects.ServiceAccounts.SignJwt(wildcardName(sa), &iamcredentials.SignJwtRequest{Payload: tc.payload}).Do()
			if tc.ok {
				if err != nil {
					t.Fatalf("rejected: %v", err)
				}

				return
			}

			requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
		})
	}
}

func TestSignRejectsBadRequestsAndDisabledAccount(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "sign-errors")
	accounts := env.creds.Projects.ServiceAccounts

	for _, payload := range []string{"", "not base64!"} {
		_, err := accounts.SignBlob(wildcardName(sa), &iamcredentials.SignBlobRequest{Payload: payload}).Do()
		requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
	}

	if _, err := env.iam.Projects.ServiceAccounts.Disable(sa.Name, &iamv1.DisableServiceAccountRequest{}).Do(); err != nil {
		t.Fatal(err)
	}

	_, err := accounts.SignBlob(wildcardName(sa), &iamcredentials.SignBlobRequest{Payload: "aGk="}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")

	_, err = accounts.SignJwt(wildcardName(sa), &iamcredentials.SignJwtRequest{Payload: "{}"}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")
}

func TestSystemManagedKeyInKeysAPI(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "sys-key-sa")
	keys := env.iam.Projects.ServiceAccounts.Keys

	signed, err := env.creds.Projects.ServiceAccounts.SignBlob(wildcardName(sa), &iamcredentials.SignBlobRequest{Payload: "aGk="}).Do()
	if err != nil {
		t.Fatal(err)
	}

	user, err := keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do()
	if err != nil {
		t.Fatal(err)
	}

	sysName := sa.Name + "/keys/" + signed.KeyId

	for _, tc := range []struct {
		filter []string
		want   map[string]string
	}{
		{nil, map[string]string{sysName: "SYSTEM_MANAGED", user.Name: "USER_MANAGED"}},
		{[]string{"SYSTEM_MANAGED"}, map[string]string{sysName: "SYSTEM_MANAGED"}},
		{[]string{"USER_MANAGED"}, map[string]string{user.Name: "USER_MANAGED"}},
		{[]string{"USER_MANAGED", "SYSTEM_MANAGED"}, map[string]string{sysName: "SYSTEM_MANAGED", user.Name: "USER_MANAGED"}},
	} {
		list, lerr := keys.List(sa.Name).KeyTypes(tc.filter...).Do()
		if lerr != nil {
			t.Fatal(lerr)
		}

		got := map[string]string{}
		for i, k := range list.Keys {
			if i > 0 && list.Keys[i-1].Name >= k.Name {
				t.Fatal("keys out of order")
			}
			got[k.Name] = k.KeyType
		}

		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("keyTypes %v = %v, want %v", tc.filter, got, tc.want)
		}
	}

	_, err = keys.List(sa.Name).KeyTypes("NOPE").Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	if got, gerr := keys.Get(sysName).Do(); gerr != nil || got.KeyType != "SYSTEM_MANAGED" || got.PrivateKeyData != "" || got.PublicKeyData != "" {
		t.Fatalf("get system key = %+v, %v", got, gerr)
	}

	// Google owns the key: a user can neither delete nor disable it.
	_, err = keys.Delete(sysName).Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")

	_, err = keys.Enable(sysName, &iamv1.EnableServiceAccountKeyRequest{}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")

	_, err = keys.Disable(sysName, &iamv1.DisableServiceAccountKeyRequest{}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")
}

// Undelete and patch keep an account's keys. Creating a new account under a
// deleted account's email does not inherit them, and other accounts keep theirs.
func TestAccountKeysAcrossLifecycle(t *testing.T) {
	env := newSignEnv(t)
	accounts := env.iam.Projects.ServiceAccounts
	sa, other := newSA(t, env.iam, "keys-life"), newSA(t, env.iam, "keys-other")

	keyNames := func(name string) string {
		t.Helper()

		list, err := accounts.Keys.List(name).Do()
		if err != nil {
			t.Fatal(err)
		}

		names := make([]string, 0, len(list.Keys))
		for _, k := range list.Keys {
			names = append(names, k.Name)
		}

		sort.Strings(names)

		return strings.Join(names, " ")
	}

	for _, a := range []*iamv1.ServiceAccount{sa, other} {
		if _, err := accounts.Keys.Create(a.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do(); err != nil {
			t.Fatal(err)
		}

		if len(env.x509Keys(a.Email)) != 2 {
			t.Fatalf("%s: want a user key and a Google-managed key", a.Email)
		}
	}

	before, otherBefore := keyNames(sa.Name), keyNames(other.Name)

	remove := func() {
		t.Helper()

		if _, err := accounts.Delete(sa.Name).Do(); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := accounts.Patch(sa.Name, &iamv1.PatchServiceAccountRequest{
		ServiceAccount: &iamv1.ServiceAccount{Description: "new"}, UpdateMask: "description",
	}).Do(); err != nil {
		t.Fatal(err)
	}

	if got := keyNames(sa.Name); got != before {
		t.Fatalf("keys after patch = %s, want %s", got, before)
	}

	remove()

	if _, err := accounts.Undelete(sa.Name, &iamv1.UndeleteServiceAccountRequest{}).Do(); err != nil {
		t.Fatal(err)
	}

	if got := keyNames(sa.Name); got != before {
		t.Fatalf("keys after undelete = %s, want %s", got, before)
	}

	// A create that fails because the account is live must not touch its keys.
	_, err := accounts.Create("projects/"+testProject, &iamv1.CreateServiceAccountRequest{AccountId: "keys-life"}).Do()
	requireAPIError(t, err, http.StatusConflict, "ALREADY_EXISTS")

	if got := keyNames(sa.Name); got != before {
		t.Fatalf("keys after a failed create = %s, want %s", got, before)
	}

	remove()
	newSA(t, env.iam, "keys-life")

	if got := keyNames(sa.Name); got != "" {
		t.Fatalf("re-created account has the old keys: %s", got)
	}

	if got := keyNames(other.Name); got != otherBefore {
		t.Fatalf("other account's keys = %s, want %s", got, otherBefore)
	}
}

// hookedIAM runs a hook around the driver calls that create an account.
type hookedIAM struct {
	*gcpiam.Mock
	onCreate  func()
	createErr error
	onListed  func() // runs once, after the keys were read
	getErr    error  // returned once by GetUser
	onGot     func() // runs once, after the account was read
}

func newHookedIAM() *hookedIAM {
	return &hookedIAM{Mock: gcpiam.New(config.NewOptions()), onCreate: func() {}}
}

func (h *hookedIAM) ListAccessKeys(ctx context.Context, user string) ([]iamdriver.AccessKeyInfo, error) {
	keys, err := h.Mock.ListAccessKeys(ctx, user)

	if hook := h.onListed; hook != nil {
		h.onListed = nil
		hook()
	}

	return keys, err
}

func (h *hookedIAM) SigningKeys(ctx context.Context, account string) (iamdriver.SigningKeys, bool) {
	keys, ok := h.Mock.SigningKeys(ctx, account)

	if hook := h.onListed; hook != nil {
		h.onListed = nil
		hook()
	}

	return keys, ok
}

func (h *hookedIAM) GetUser(ctx context.Context, name string) (*iamdriver.UserInfo, error) {
	if err := h.getErr; err != nil {
		h.getErr = nil
		return nil, err
	}

	user, err := h.Mock.GetUser(ctx, name)

	if hook := h.onGot; hook != nil {
		h.onGot = nil
		hook()
	}

	return user, err
}

func (h *hookedIAM) CreateUser(ctx context.Context, cfg iamdriver.UserConfig) (*iamdriver.UserInfo, error) {
	h.onCreate()

	if h.createErr != nil {
		return nil, h.createErr
	}

	return h.Mock.CreateUser(ctx, cfg)
}

// A conflicting create leaves the live key usable. Delete moves it to the
// driver's tombstone before a new account can use the same email.
func TestRecreateNeverExposesOldKeys(t *testing.T) {
	drv, h, email, call := recreateEnv(t)
	ctx := context.Background()
	drv.onCreate = func() {
		if _, err := h.VerificationKeys(ctx, email, ""); err != nil {
			t.Errorf("live account locked: %v", err)
		}
	}
	if code := call(http.MethodPost, "", recreateBody); code != http.StatusConflict {
		t.Fatalf("duplicate create = %d", code)
	}
	if code := call(http.MethodDelete, "/"+email, ""); code != http.StatusOK {
		t.Fatalf("delete = %d", code)
	}
	drv.onCreate = func() {
		if _, err := h.VerificationKeys(ctx, email, ""); !errors.Is(err, oauth.ErrAccountNotFound) {
			t.Errorf("deleted account lookup = %v", err)
		}
	}
	if code := call(http.MethodPost, "", recreateBody); code != http.StatusOK {
		t.Fatalf("recreate = %d", code)
	}
	if _, err := h.VerificationKeys(ctx, email, ""); !errors.Is(err, oauth.ErrKeyNotFound) {
		t.Fatalf("new account lookup = %v", err)
	}
}

// A failed account lookup during create still revokes the deleted account's
// tokens: only a live account may keep them.
func TestRecreateRevokesTokensWhenLookupFails(t *testing.T) {
	drv, _, email, call, tokens := recreateTokenEnv(t)

	old, err := tokens.IssueAccessToken(context.Background(), email, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	if code := call(http.MethodDelete, "/"+email, ""); code != http.StatusOK {
		t.Fatalf("delete = %d", code)
	}

	drv.getErr = cerrors.New(cerrors.Throttled, "try again")

	if code := call(http.MethodPost, "", recreateBody); code != http.StatusOK {
		t.Fatalf("recreate = %d", code)
	}

	if _, err := tokens.AccessToken(context.Background(), old.Token); err == nil {
		t.Error("the deleted account's token works for the new account")
	}
}

// A delete and re-create that overlaps generateAccessToken does not leave the
// new account with a token that was issued to the old one.
func TestTokenIssuedDuringRecreateIsRevoked(t *testing.T) {
	drv, h, email, _, tokens := recreateTokenEnv(t)
	base := "/v1/projects/" + testProject + "/serviceAccounts"
	send := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))

		return rec
	}

	replaced := make(chan struct{})

	drv.onGot = func() {
		go func() {
			defer close(replaced)

			send(http.MethodDelete, base+"/"+email, "")
			send(http.MethodPost, base, recreateBody)
		}()

		select {
		case <-replaced:
		case <-time.After(200 * time.Millisecond):
		}
	}

	rec := send(http.MethodPost, base+"/"+email+":generateAccessToken",
		`{"scope":["https://www.googleapis.com/auth/cloud-platform"]}`)
	<-replaced

	if rec.Code != http.StatusOK {
		t.Fatalf("generateAccessToken = %d %s", rec.Code, rec.Body)
	}

	var out struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.AccessToken == "" {
		t.Fatalf("token response %s: %v", rec.Body, err)
	}

	if _, err := tokens.AccessToken(context.Background(), out.AccessToken); err == nil {
		t.Error("the old account's token works for the new account")
	}
}

// recreateTokenEnv is recreateEnv with access tokens.
func recreateTokenEnv(t *testing.T) (drv *hookedIAM, h *iam.Handler, email string,
	call func(method, path, body string) int, tokens iamdriver.AccessTokens) {
	t.Helper()

	tokens = oauthprov.New(config.NewOptions())
	drv, h, email, call = recreateEnv(t, iam.WithAccessTokens(tokens))

	return drv, h, email, call, tokens
}

// recreateEnv is a handler over a hooked driver holding one account with a key.
func recreateEnv(t *testing.T, opts ...iam.Option) (drv *hookedIAM, h *iam.Handler, email string, call func(method, path, body string) int) {
	t.Helper()

	drv = newHookedIAM()
	h = iam.New(drv, opts...)
	email = "re-create@" + testProject + ".iam.gserviceaccount.com"
	call = func(method, path, body string) int {
		rec := httptest.NewRecorder()
		path = "/v1/projects/" + testProject + "/serviceAccounts" + path
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))

		return rec.Code
	}

	if code := call(http.MethodPost, "", recreateBody); code != http.StatusOK {
		t.Fatalf("create = %d", code)
	}

	if code := call(http.MethodPost, "/"+email+"/keys", "{}"); code != http.StatusOK {
		t.Fatalf("create key = %d", code)
	}

	return drv, h, email, call
}

const recreateBody = `{"accountId":"re-create"}`

// The whole delete and re-create happens while the old keys are being read.
func TestKeysReadBeforeRecreateDoNotVerify(t *testing.T) {
	drv, h, email, call := recreateEnv(t)

	drv.onListed = func() {
		if code := call(http.MethodDelete, "/"+email, ""); code != http.StatusOK {
			t.Errorf("delete = %d", code)
		}

		if code := call(http.MethodPost, "", recreateBody); code != http.StatusOK {
			t.Errorf("re-create = %d", code)
		}
	}

	if keys, err := h.VerificationKeys(context.Background(), email, ""); !errors.Is(err, oauth.ErrAccountNotFound) {
		t.Fatalf("keys of the deleted account verify: %d keys, %v", len(keys), err)
	}
}

// Deleting a disabled account clears its disabled bit. A lookup that read the
// keys before must not take the account for an enabled one.
func TestDeleteDuringLookupDoesNotEnableKeys(t *testing.T) {
	drv, h, email, call := recreateEnv(t)

	if code := call(http.MethodPost, "/"+email+":disable", "{}"); code != http.StatusOK {
		t.Fatalf("disable = %d", code)
	}

	drv.onListed = func() {
		if code := call(http.MethodDelete, "/"+email, ""); code != http.StatusOK {
			t.Errorf("delete = %d", code)
		}
	}

	if keys, err := h.VerificationKeys(context.Background(), email, ""); err == nil {
		t.Fatalf("%d keys of a disabled, deleted account verify", len(keys))
	}
}

// A PATCH whose body is still arriving does not block other requests.
func TestSlowPatchBodyDoesNotBlockDelete(t *testing.T) {
	_, h, email, call := recreateEnv(t)

	for _, path := range []string{"/serviceAccounts/" + email, "/roles/some.role"} {
		body, send := io.Pipe()
		reading := make(chan struct{})
		patched := make(chan struct{})

		go func() {
			defer close(patched)

			req := httptest.NewRequest(http.MethodPatch, "/v1/projects/"+testProject+path, body)
			h.ServeHTTP(httptest.NewRecorder(), req)
		}()

		go func() {
			// Returns once the handler reads, so it is inside the PATCH by then.
			_, _ = send.Write([]byte("{"))
			close(reading)
		}()

		<-reading

		done := make(chan struct{})

		go func() {
			defer close(done)

			call(http.MethodDelete, "/missing@"+testProject+".iam.gserviceaccount.com", "")
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("delete waits for the body of PATCH %s", path)
		}

		_ = send.Close()

		<-patched
		<-done
	}
}

// A create that failed leaves nothing locked: the deleted account can still be
// undeleted and used with its keys.
func TestFailedCreateDoesNotLockUndelete(t *testing.T) {
	drv, h, email, call := recreateEnv(t)

	if code := call(http.MethodDelete, "/"+email, ""); code != http.StatusOK {
		t.Fatalf("delete = %d", code)
	}

	drv.createErr = cerrors.New(cerrors.Unavailable, "driver down")

	if code := call(http.MethodPost, "", recreateBody); code == http.StatusOK {
		t.Fatal("create succeeded with the driver down")
	}

	drv.createErr = nil

	if code := call(http.MethodPost, "/"+email+":undelete", "{}"); code != http.StatusOK {
		t.Fatalf("undelete = %d", code)
	}

	if _, err := h.VerificationKeys(context.Background(), email, ""); err != nil {
		t.Fatalf("undeleted account cannot sign in: %v", err)
	}
}

// A delete that lands in the middle of a create lets the create make a new
// account, and the deleted account's tokens stop working.
func TestDeleteDuringCreateRevokesOldTokens(t *testing.T) {
	drv, _, email, call, tokens := recreateTokenEnv(t)

	old, err := tokens.IssueAccessToken(context.Background(), email, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	drv.onCreate = func() {
		drv.onCreate = func() {}

		if code := call(http.MethodDelete, "/"+email, ""); code != http.StatusOK {
			t.Errorf("delete = %d", code)
		}
	}

	if code := call(http.MethodPost, "", recreateBody); code != http.StatusOK {
		t.Fatalf("create after the delete = %d, want 200", code)
	}

	if _, err := tokens.AccessToken(context.Background(), old.Token); err == nil {
		t.Error("the deleted account's token works for the new account")
	}
}

func TestPublicKeyEndpoints(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "pub-keys")
	keys := env.iam.Projects.ServiceAccounts.Keys

	// A verifier that caches the keys before the first signature already gets
	// the key that will sign.
	before := env.x509Keys(sa.Email)

	signed, err := env.creds.Projects.ServiceAccounts.SignBlob(wildcardName(sa), &iamcredentials.SignBlobRequest{Payload: "aGk="}).Do()
	if err != nil {
		t.Fatal(err)
	}

	if len(before) != 1 || before[signed.KeyId] == nil {
		t.Fatalf("published before signing: %v, signed with %s", before, signed.KeyId)
	}

	user, err := keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do()
	if err != nil {
		t.Fatal(err)
	}

	userID := user.Name[strings.LastIndex(user.Name, "/")+1:]

	if env.x509Keys(sa.Email)[userID] == nil {
		t.Fatal("a user-managed key must be published too")
	}

	if _, err = keys.Disable(user.Name, &iamv1.DisableServiceAccountKeyRequest{}).Do(); err != nil {
		t.Fatal(err)
	}

	if env.x509Keys(sa.Email)[userID] != nil {
		t.Fatal("a disabled key must not be published")
	}

	for _, path := range []string{
		"/service_accounts/v1/metadata/x509/nope@demo-project.iam.gserviceaccount.com",
	} {
		var e struct{ Error struct{ Status string } }
		if code := env.getJSON(path, &e); code != http.StatusNotFound || e.Error.Status != "NOT_FOUND" {
			t.Errorf("GET %s = %d %+v, want 404 NOT_FOUND", path, code, e)
		}
	}
}

func TestSignBlobByUniqueID(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "unique-signer")
	got, err := env.creds.Projects.ServiceAccounts.SignBlob("projects/-/serviceAccounts/"+sa.UniqueId, &iamcredentials.SignBlobRequest{Payload: "aGk="}).Do()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := base64.StdEncoding.DecodeString(got.SignedBlob)
	if err != nil {
		t.Fatal(err)
	}
	verifyRS256(t, env.x509Keys(sa.Email)[got.KeyId], []byte("hi"), sig)
}

func TestSignAtUserKeyQuota(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "quota-signer")
	keys := env.iam.Projects.ServiceAccounts.Keys
	for range 10 {
		if _, err := keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do(); err != nil {
			t.Fatal(err)
		}
	}
	signed, err := env.creds.Projects.ServiceAccounts.SignBlob(wildcardName(sa), &iamcredentials.SignBlobRequest{Payload: "aGk="}).Do()
	if err != nil {
		t.Fatal(err)
	}
	list, err := keys.List(sa.Name).KeyTypes("SYSTEM_MANAGED").Do()
	if err != nil || len(list.Keys) != 1 || list.Keys[0].Name != sa.Name+"/keys/"+signed.KeyId {
		t.Fatalf("system keys = %v, %v", list, err)
	}
	_, err = keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")
}

func TestGetPublicKeyData(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "public-data")
	keys := env.iam.Projects.ServiceAccounts.Keys
	user, err := keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do()
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range env.x509Keys(sa.Email) {
		name := sa.Name + "/keys/" + id
		for _, format := range []string{"TYPE_NONE", "TYPE_X509_PEM_FILE", "TYPE_RAW_PUBLIC_KEY"} {
			k, err := keys.Get(name).PublicKeyType(format).Do()
			if err != nil || k.PrivateKeyData != "" {
				t.Fatalf("get %s: %v", format, err)
			}
			if format == "TYPE_NONE" {
				if k.PublicKeyData != "" {
					t.Error("unexpected public key")
				}
				continue
			}
			data, err := base64.StdEncoding.DecodeString(k.PublicKeyData)
			if err != nil {
				t.Fatal(err)
			}
			var pub any
			if format == "TYPE_X509_PEM_FILE" {
				block, _ := pem.Decode(data)
				if block == nil {
					t.Fatal("missing certificate")
				}
				cert, err := x509.ParseCertificate(block.Bytes)
				if err != nil {
					t.Fatal(err)
				}
				pub = cert.PublicKey
			} else {
				pub, err = x509.ParsePKIXPublicKey(data)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !want.Equal(pub) {
				t.Fatalf("wrong public key for %s", id)
			}
		}
	}
	_, err = keys.Get(user.Name).PublicKeyType("BAD").Do()
	requireAPIError(t, err, 400, "INVALID_ARGUMENT")
}

func TestDuplicateKeyTypes(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "duplicate-filter")
	_, err := env.iam.Projects.ServiceAccounts.Keys.List(sa.Name).KeyTypes("USER_MANAGED", "SYSTEM_MANAGED", "USER_MANAGED").Do()
	requireAPIError(t, err, 400, "INVALID_ARGUMENT")
}

// A restored driver may already carry disabled state when the handler starts.
func TestDriverDisabledSigningKey(t *testing.T) {
	drv, _, email, call := recreateEnv(t)
	path := "/" + email + ":signBlob"
	const body = `{"payload":"aGk="}`
	if code := call(http.MethodPost, path, body); code != http.StatusOK {
		t.Fatalf("sign = %d", code)
	}

	ctx := context.Background()
	keys, err := drv.ListAccessKeys(ctx, email)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, key := range keys {
		block, _ := pem.Decode([]byte(key.SecretAccessKey))
		if block == nil || block.Headers["Key-Algorithm"] != "KEY_ALG_RSA_2048" {
			t.Fatal("missing stored key algorithm")
		}
		if block.Headers["Key-Type"] == "SYSTEM_MANAGED" {
			id = key.AccessKeyID
		}
	}
	if id == "" {
		t.Fatal("missing system key")
	}
	if err = drv.SetAccessKeyDisabled(ctx, email, id, true); err != nil {
		t.Fatal(err)
	}

	h := iam.New(drv)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/projects/-/serviceAccounts"+path, strings.NewReader(body)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "FAILED_PRECONDITION") {
		t.Fatalf("disabled signature = %d %s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/service_accounts/v1/jwk/"+email, nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), id) {
		t.Fatalf("disabled key publication = %d %s", rec.Code, rec.Body)
	}
}

// A driver with only the portable interface, such as a logging wrapper, still
// answers testIamPermissions.
func TestTestIamPermissionsWithPortableDriver(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	h := gcpserver.New(gcpserver.Drivers{IAM: struct{ iamdriver.IAM }{cloud.IAM}})

	const account = "portable-sa@" + testProject + ".iam.gserviceaccount.com"

	base := "/v1/projects/" + testProject + "/serviceAccounts"
	if code, out := call(h, http.MethodPost, base, `{"accountId":"portable-sa"}`); code != http.StatusOK {
		t.Fatalf("create = %d %s", code, out)
	}

	code, out := call(h, http.MethodPost, base+"/"+account+":testIamPermissions",
		`{"permissions":["iam.serviceAccounts.get"]}`)
	if code != http.StatusOK || !strings.Contains(out, "iam.serviceAccounts.get") {
		t.Fatalf("testIamPermissions = %d %s, want 200 with the permission", code, out)
	}
}

// A keys:upload without a certificate and an unknown method are refused. Neither
// may create a key.
func TestUnknownKeyCollectionMethodCreatesNothing(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "collection-sa")

	for verb, want := range map[string]int{"upload": http.StatusBadRequest, "nope": http.StatusNotFound} {
		if code, out := iamCall(t, svc, http.MethodPost, "/v1/"+sa.Name+"/keys:"+verb, `{}`, ""); code != want {
			t.Errorf("keys:%s = %d %v, want %d", verb, code, out, want)
		}
	}

	keys, err := svc.Projects.ServiceAccounts.Keys.List(sa.Name).Do()
	if err != nil || len(keys.Keys) != 0 {
		t.Fatalf("keys = %+v, %v, want none", keys, err)
	}
}
