package sshpublickeys_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// Real OpenSSH authorized_keys lines (ed25519) — stand-ins for keys a caller
// could actually have generated.
const (
	validKeyA = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILLQzj6zPrPl44uI8cOTzRFrek7E8SUa9+Dd9cM8MxKv a@cloudemu"
	validKeyB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINy3X3H0rY6nziWFtSMRfv58ReXKe8wnX2NdCOHeqwz6 b@cloudemu"
)

func newKeyValidationServer(t *testing.T) *httptest.Server {
	t.Helper()

	// A FakeClock on both the provider and the server, so nothing in this
	// suite depends on the real time.
	clk := config.NewFakeClock(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
	cloudP := cloudemu.NewAzure(config.WithClock(clk))
	srv := azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines,
		SSHPublicKeys:   cloudP.VirtualMachines,
		Clock:           clk,
	})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)

	ensureRG(t, ts, "sub-1", "rg-1")

	return ts
}

func keyPath(name string) string {
	return "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/sshPublicKeys/" +
		name + "?api-version=2023-09-01"
}

func doKeyReq(t *testing.T, ts *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()

	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("{}")
	}

	req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	out := map[string]any{}

	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil && resp.StatusCode == http.StatusOK {
		t.Fatalf("%s %s: decode: %v", method, path, err)
	}

	return resp.StatusCode, out
}

func putKeyBody(publicKey string) string {
	return `{"location":"eastus","properties":{"publicKey":"` + publicKey + `"}}`
}

// putKeyBodyQuoted JSON-escapes the value, for keys carrying newlines.
func putKeyBodyQuoted(publicKey string) string {
	return `{"location":"eastus","properties":{"publicKey":` + strconv.Quote(publicKey) + `}}`
}

func storedPublicKey(t *testing.T, ts *httptest.Server, name string) string {
	t.Helper()

	status, body := doKeyReq(t, ts, http.MethodGet, keyPath(name), "")
	if status != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", name, status)
	}

	props, _ := body["properties"].(map[string]any)

	got, _ := props["publicKey"].(string)

	return got
}

func assertInvalidKeyError(t *testing.T, status int, body map[string]any, what string) {
	t.Helper()

	if status != http.StatusBadRequest {
		t.Fatalf("%s status = %d, want 400", what, status)
	}

	errObj, _ := body["error"].(map[string]any)
	if errObj["code"] != "InvalidParameter" {
		t.Errorf("%s error code = %v, want InvalidParameter", what, errObj["code"])
	}
}

// TestSSHKeyValidationRefusesNonKey proves Azure parity: a publicKey that is
// not a valid SSH public key is refused with 400 on PUT and PATCH, nothing is
// created or changed, and a create without a publicKey keeps working.
func TestSSHKeyValidationRefusesNonKey(t *testing.T) {
	ts := newKeyValidationServer(t)

	// PUT with a non-key value: refused, and no key is created.
	status, body := doKeyReq(t, ts, http.MethodPut, keyPath("bad"), putKeyBody("hello"))
	assertInvalidKeyError(t, status, body, "PUT hello")

	if status, _ := doKeyReq(t, ts, http.MethodGet, keyPath("bad"), ""); status != http.StatusNotFound {
		t.Errorf("GET refused key status = %d, want 404", status)
	}

	// PUT with a valid key works.
	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("k1"), putKeyBody(validKeyA)); status != http.StatusOK {
		t.Fatalf("PUT valid key status = %d, want 200", status)
	}

	// A refused PUT over the same name leaves the old key untouched.
	status, body = doKeyReq(t, ts, http.MethodPut, keyPath("k1"), putKeyBody("hello"))
	assertInvalidKeyError(t, status, body, "PUT hello over existing")

	if got := storedPublicKey(t, ts, "k1"); got != validKeyA {
		t.Errorf("after refused PUT publicKey = %q, want untouched %q", got, validKeyA)
	}

	// A refused PATCH leaves the key untouched too.
	status, body = doKeyReq(t, ts, http.MethodPatch, keyPath("k1"),
		`{"properties":{"publicKey":"hello"}}`)
	assertInvalidKeyError(t, status, body, "PATCH hello")

	if got := storedPublicKey(t, ts, "k1"); got != validKeyA {
		t.Errorf("after refused PATCH publicKey = %q, want untouched %q", got, validKeyA)
	}

	// A PATCH with a valid new key still updates in place.
	if status, _ := doKeyReq(t, ts, http.MethodPatch, keyPath("k1"), putKeyBody(validKeyB)); status != http.StatusOK {
		t.Fatalf("PATCH valid key status = %d, want 200", status)
	}

	if got := storedPublicKey(t, ts, "k1"); got != validKeyB {
		t.Errorf("after valid PATCH publicKey = %q, want %q", got, validKeyB)
	}

	// Creating without a publicKey keeps working, and a tags-only PATCH on
	// such a key is not refused: the tag is stored and the (provider-minted)
	// key material is left exactly as it was.
	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("nokey"), `{"location":"eastus"}`); status != http.StatusOK {
		t.Fatalf("PUT without publicKey status = %d, want 200", status)
	}

	keyBefore := storedPublicKey(t, ts, "nokey")

	if status, _ := doKeyReq(t, ts, http.MethodPatch, keyPath("nokey"), `{"tags":{"team":"infra"}}`); status != http.StatusOK {
		t.Fatalf("tags-only PATCH status = %d, want 200", status)
	}

	_, getBody := doKeyReq(t, ts, http.MethodGet, keyPath("nokey"), "")

	tags, _ := getBody["tags"].(map[string]any)
	if tags["team"] != "infra" {
		t.Errorf("tags after tags-only PATCH = %v, want team=infra stored", tags)
	}

	if got := storedPublicKey(t, ts, "nokey"); got != keyBefore {
		t.Errorf("publicKey after tags-only PATCH = %q, want unchanged %q", got, keyBefore)
	}
}

// TestSSHPublicKeyInternalTagInTagsIsIgnored proves a caller-supplied
// internal (cloudemu:) tag in tags cannot lose or replace the stored key:
// on PUT without properties.publicKey the internal publicKey tag is dropped
// and the request proceeds as an ordinary PUT without a key, and on PATCH
// it never becomes the key material.
func TestSSHPublicKeyInternalTagInTagsIsIgnored(t *testing.T) {
	ts := newKeyValidationServer(t)

	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("k1"), putKeyBody(validKeyA)); status != http.StatusOK {
		t.Fatalf("PUT valid key status = %d, want 200", status)
	}

	// PUT with only the internal tag set to a non-key: the existing key must
	// not be lost to a 400 raised after its deletion, and the tag value must
	// not become the stored key.
	status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("k1"),
		`{"location":"eastus","tags":{"cloudemu:publicKey":"hello"}}`)
	if status != http.StatusOK {
		t.Fatalf("PUT internal-tag-only status = %d, want 200 (existing key must survive)", status)
	}

	if got := storedPublicKey(t, ts, "k1"); got == "hello" {
		t.Errorf("after internal-tag PUT publicKey = %q, want internal tag ignored", got)
	}

	// A fresh key created the same way also ignores the internal tag.
	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("k2"),
		`{"location":"eastus","tags":{"cloudemu:publicKey":"hello"}}`); status != http.StatusOK {
		t.Fatalf("PUT internal tag on new key status = %d, want 200", status)
	}

	if got := storedPublicKey(t, ts, "k2"); got == "hello" {
		t.Errorf("new key publicKey = %q, want internal tag ignored", got)
	}

	// A valid PUT over an existing key still replaces the key material.
	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("k1"), putKeyBody(validKeyB)); status != http.StatusOK {
		t.Fatalf("PUT valid key over existing status = %d, want 200", status)
	}

	if got := storedPublicKey(t, ts, "k1"); got != validKeyB {
		t.Errorf("after valid PUT over existing publicKey = %q, want %q", got, validKeyB)
	}

	// PATCH carrying the internal tag: user tags apply, key material and
	// the old key are untouched by the bogus internal value.
	status, body := doKeyReq(t, ts, http.MethodPatch, keyPath("k1"),
		`{"tags":{"cloudemu:publicKey":"hello","team":"infra"}}`)
	if status != http.StatusOK {
		t.Fatalf("PATCH internal tag status = %d, want 200", status)
	}

	tags, _ := body["tags"].(map[string]any)
	if tags["team"] != "infra" {
		t.Errorf("after PATCH tags = %v, want team=infra applied", tags)
	}

	if got := storedPublicKey(t, ts, "k1"); got != validKeyB {
		t.Errorf("after PATCH internal tag publicKey = %q, want preserved %q", got, validKeyB)
	}

	// PATCH with the internal tag on a key created without a publicKey:
	// also ignored, never stored as the key.
	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("nokey"), `{"location":"eastus"}`); status != http.StatusOK {
		t.Fatalf("PUT without publicKey status = %d, want 200", status)
	}

	if status, _ := doKeyReq(t, ts, http.MethodPatch, keyPath("nokey"),
		`{"tags":{"cloudemu:publicKey":"hello"}}`); status != http.StatusOK {
		t.Fatalf("PATCH internal tag on nokey status = %d, want 200", status)
	}

	if got := storedPublicKey(t, ts, "nokey"); got == "hello" {
		t.Errorf("nokey publicKey = %q, want internal tag ignored", got)
	}
}

// TestSSHKeyValidationRefusesMultilineKey proves a publicKey carrying more
// than one line — a junk line before a real key, or two keys — is refused
// with 400 and creates/changes nothing, while a single-line key with a
// trailing newline (the form ssh.MarshalAuthorizedKey emits) is accepted.
func TestSSHKeyValidationRefusesMultilineKey(t *testing.T) {
	ts := newKeyValidationServer(t)

	// Junk line before a real key: refused, nothing created.
	status, body := doKeyReq(t, ts, http.MethodPut, keyPath("bad"),
		putKeyBodyQuoted("hello\n"+validKeyA))
	assertInvalidKeyError(t, status, body, "PUT hello+key multiline")

	if status, _ := doKeyReq(t, ts, http.MethodGet, keyPath("bad"), ""); status != http.StatusNotFound {
		t.Errorf("GET refused multiline key status = %d, want 404", status)
	}

	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("k1"), putKeyBody(validKeyA)); status != http.StatusOK {
		t.Fatalf("PUT valid key status = %d, want 200", status)
	}

	// Two keys in one value: refused, the old key is untouched.
	status, body = doKeyReq(t, ts, http.MethodPut, keyPath("k1"),
		putKeyBodyQuoted(validKeyA+"\n"+validKeyB))
	assertInvalidKeyError(t, status, body, "PUT two keys")

	if got := storedPublicKey(t, ts, "k1"); got != validKeyA {
		t.Errorf("after refused two-key PUT publicKey = %q, want untouched %q", got, validKeyA)
	}

	// A blank line after the key is a second line ending, not a trailing
	// newline: refused, the old key is untouched.
	status, body = doKeyReq(t, ts, http.MethodPut, keyPath("k1"),
		putKeyBodyQuoted(validKeyB+"\n\n"))
	assertInvalidKeyError(t, status, body, "PUT key with blank line after")

	if got := storedPublicKey(t, ts, "k1"); got != validKeyA {
		t.Errorf("after refused blank-line PUT publicKey = %q, want untouched %q", got, validKeyA)
	}

	// Multiline PATCH: refused, the old key is untouched.
	status, body = doKeyReq(t, ts, http.MethodPatch, keyPath("k1"),
		putKeyBodyQuoted("hello\n"+validKeyB))
	assertInvalidKeyError(t, status, body, "PATCH hello+key multiline")

	if got := storedPublicKey(t, ts, "k1"); got != validKeyA {
		t.Errorf("after refused multiline PATCH publicKey = %q, want untouched %q", got, validKeyA)
	}

	// A single trailing newline is fine (MarshalAuthorizedKey form).
	if status, _ := doKeyReq(t, ts, http.MethodPatch, keyPath("k1"),
		putKeyBodyQuoted(validKeyB+"\n")); status != http.StatusOK {
		t.Fatalf("PATCH key with trailing newline status = %d, want 200", status)
	}

	if got := storedPublicKey(t, ts, "k1"); got != validKeyB+"\n" {
		t.Errorf("after trailing-newline PATCH publicKey = %q, want stored verbatim %q", got, validKeyB+"\n")
	}
}

// assertSDKInvalidParameter proves err is the SDK surface of Azure's refusal:
// an *azcore.ResponseError with HTTP 400 and error code InvalidParameter.
func assertSDKInvalidParameter(t *testing.T, err error, what string) {
	t.Helper()

	if err == nil {
		t.Fatalf("%s: SDK call succeeded, want 400 InvalidParameter", what)
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("%s: error = %T %v, want *azcore.ResponseError", what, err, err)
	}

	if respErr.StatusCode != http.StatusBadRequest {
		t.Errorf("%s: status = %d, want 400", what, respErr.StatusCode)
	}

	if respErr.ErrorCode != "InvalidParameter" {
		t.Errorf("%s: error code = %q, want InvalidParameter", what, respErr.ErrorCode)
	}
}

// TestSDKSSHKeyValidationRefusesInvalidPUTAndPATCH proves the refusal reaches
// real armcompute SDK callers (not just raw HTTP): an invalid publicKey on
// PUT (Create) and PATCH (Update) over an existing key surfaces as HTTP 400
// InvalidParameter, and the stored key and tags are unchanged afterwards.
func TestSDKSSHKeyValidationRefusesInvalidPUTAndPATCH(t *testing.T) {
	ts := newKeyValidationServer(t)
	client := newSSHClient(t, ts)
	ctx := context.Background()

	if _, err := client.Create(ctx, "rg-1", "sdkk", armcompute.SSHPublicKeyResource{
		Location:   to.Ptr("eastus"),
		Tags:       map[string]*string{"env": to.Ptr("test")},
		Properties: &armcompute.SSHPublicKeyResourceProperties{PublicKey: to.Ptr(validKeyA)},
	}, nil); err != nil {
		t.Fatalf("SDK create valid key: %v", err)
	}

	assertUnchanged := func(what string) {
		t.Helper()

		got, err := client.Get(ctx, "rg-1", "sdkk", nil)
		if err != nil {
			t.Fatalf("%s: SDK Get after refused call: %v", what, err)
		}

		if got.Properties == nil || got.Properties.PublicKey == nil || *got.Properties.PublicKey != validKeyA {
			t.Errorf("%s: stored publicKey = %v, want unchanged %q", what, got.Properties, validKeyA)
		}

		if got.Tags["env"] == nil || *got.Tags["env"] != "test" {
			t.Errorf("%s: stored tags = %v, want env=test unchanged", what, got.Tags)
		}

		if _, ok := got.Tags["team"]; ok {
			t.Errorf("%s: refused call changed tags: %v", what, got.Tags)
		}
	}

	// Invalid PUT over the existing key.
	_, err := client.Create(ctx, "rg-1", "sdkk", armcompute.SSHPublicKeyResource{
		Location:   to.Ptr("eastus"),
		Tags:       map[string]*string{"team": to.Ptr("infra")},
		Properties: &armcompute.SSHPublicKeyResourceProperties{PublicKey: to.Ptr("hello")},
	}, nil)
	assertSDKInvalidParameter(t, err, "SDK PUT invalid over existing")
	assertUnchanged("after refused SDK PUT")

	// Invalid PATCH over the existing key.
	_, err = client.Update(ctx, "rg-1", "sdkk", armcompute.SSHPublicKeyUpdateResource{
		Tags:       map[string]*string{"team": to.Ptr("infra")},
		Properties: &armcompute.SSHPublicKeyResourceProperties{PublicKey: to.Ptr("hello")},
	}, nil)
	assertSDKInvalidParameter(t, err, "SDK PATCH invalid over existing")
	assertUnchanged("after refused SDK PATCH")

	// A valid key followed by a blank line (two trailing newlines) is also
	// refused through the real SDK, and the stored key is unchanged.
	_, err = client.Create(ctx, "rg-1", "sdkk", armcompute.SSHPublicKeyResource{
		Location:   to.Ptr("eastus"),
		Tags:       map[string]*string{"team": to.Ptr("infra")},
		Properties: &armcompute.SSHPublicKeyResourceProperties{PublicKey: to.Ptr(validKeyB + "\n\n")},
	}, nil)
	assertSDKInvalidParameter(t, err, "SDK PUT key with blank line after")
	assertUnchanged("after refused SDK PUT with blank line")

	// Invalid PUT on a new name creates nothing.
	_, err = client.Create(ctx, "rg-1", "sdkbad", armcompute.SSHPublicKeyResource{
		Location:   to.Ptr("eastus"),
		Properties: &armcompute.SSHPublicKeyResourceProperties{PublicKey: to.Ptr("hello")},
	}, nil)
	assertSDKInvalidParameter(t, err, "SDK PUT invalid on new key")

	if _, err := client.Get(ctx, "rg-1", "sdkbad", nil); err == nil {
		t.Error("SDK Get refused new key succeeded, want error (nothing created)")
	}
}

// TestSSHKeyGeneratedKeyPairReplacesStoredKey proves generateKeyPair updates
// the stored key a later GET returns, also when a publicKey tag was recorded
// earlier: after a PUT with a supplied key, and after a keyless PUT plus a
// tags-only PATCH (which records the provider-minted placeholder).
func TestSSHKeyGeneratedKeyPairReplacesStoredKey(t *testing.T) {
	ts := newKeyValidationServer(t)

	generate := func(name string) string {
		t.Helper()

		path := "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/sshPublicKeys/" +
			name + "/generateKeyPair?api-version=2023-09-01"

		status, out := doKeyReq(t, ts, http.MethodPost, path, "{}")
		if status != http.StatusOK {
			t.Fatalf("generateKeyPair %s status = %d, want 200", name, status)
		}

		generated, _ := out["publicKey"].(string)
		if generated == "" {
			t.Fatalf("generateKeyPair %s returned no publicKey: %v", name, out)
		}

		return generated
	}

	// PUT with a supplied key, then generate: GET returns the generated key.
	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("k1"), putKeyBody(validKeyA)); status != http.StatusOK {
		t.Fatalf("PUT valid key status = %d, want 200", status)
	}

	generated := generate("k1")

	if generated == validKeyA {
		t.Fatalf("generated key unexpectedly equals the PUT key")
	}

	if got := storedPublicKey(t, ts, "k1"); got != generated {
		t.Errorf("after generate, GET publicKey = %q, want generated %q", got, generated)
	}

	// Keyless PUT, tags-only PATCH, then generate: GET returns the generated
	// key, not the placeholder the PATCH recorded.
	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("k2"),
		`{"location":"eastus","properties":{}}`); status != http.StatusOK {
		t.Fatalf("PUT keyless status = %d, want 200", status)
	}

	if status, _ := doKeyReq(t, ts, http.MethodPatch, keyPath("k2"),
		`{"tags":{"team":"infra"}}`); status != http.StatusOK {
		t.Fatalf("PATCH tags-only status = %d, want 200", status)
	}

	generated = generate("k2")

	if generated == "mock-public-key-k2" {
		t.Fatalf("generated key unexpectedly equals the placeholder")
	}

	if got := storedPublicKey(t, ts, "k2"); got != generated {
		t.Errorf("after generate, GET publicKey = %q, want generated %q", got, generated)
	}
}

// TestSDKSSHPublicKeyGeneratedKeyReadback drives the generated-key readback
// through a real armcompute client: after GenerateKeyPair, a Get returns the
// generated key — both when the resource was created with a supplied key and
// when it was created keyless and received a tags-only update first (which
// records the provider-minted placeholder).
func TestSDKSSHPublicKeyGeneratedKeyReadback(t *testing.T) {
	ts := newKeyValidationServer(t)

	client := newSSHClient(t, ts)
	ctx := context.Background()

	getPublicKey := func(name string) string {
		t.Helper()

		got, err := client.Get(ctx, "rg-1", name, nil)
		if err != nil {
			t.Fatalf("Get %s: %v", name, err)
		}

		if got.Properties == nil || got.Properties.PublicKey == nil {
			t.Fatalf("Get %s returned no publicKey: %+v", name, got.Properties)
		}

		return *got.Properties.PublicKey
	}

	generate := func(name string) string {
		t.Helper()

		resp, err := client.GenerateKeyPair(ctx, "rg-1", name, nil)
		if err != nil {
			t.Fatalf("GenerateKeyPair %s: %v", name, err)
		}

		if resp.PublicKey == nil || *resp.PublicKey == "" {
			t.Fatalf("GenerateKeyPair %s returned no publicKey", name)
		}

		return *resp.PublicKey
	}

	if _, err := client.Create(ctx, "rg-1", "sdk-gen-a",
		armcompute.SSHPublicKeyResource{
			Location:   to.Ptr("eastus"),
			Properties: &armcompute.SSHPublicKeyResourceProperties{PublicKey: to.Ptr(validKeyA)},
		}, nil); err != nil {
		t.Fatalf("Create with key: %v", err)
	}

	generated := generate("sdk-gen-a")

	if generated == validKeyA {
		t.Fatal("generated key unexpectedly equals the supplied key")
	}

	if got := getPublicKey("sdk-gen-a"); got != generated {
		t.Errorf("after generate, Get publicKey = %q, want generated %q", got, generated)
	}

	created, err := client.Create(ctx, "rg-1", "sdk-gen-b",
		armcompute.SSHPublicKeyResource{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatalf("Create keyless: %v", err)
	}

	placeholder := ""
	if created.Properties != nil && created.Properties.PublicKey != nil {
		placeholder = *created.Properties.PublicKey
	}

	if _, err := client.Update(ctx, "rg-1", "sdk-gen-b",
		armcompute.SSHPublicKeyUpdateResource{
			Tags: map[string]*string{"team": to.Ptr("infra")},
		}, nil); err != nil {
		t.Fatalf("tags-only Update: %v", err)
	}

	generated = generate("sdk-gen-b")

	if placeholder != "" && generated == placeholder {
		t.Fatal("generated key unexpectedly equals the placeholder")
	}

	if got := getPublicKey("sdk-gen-b"); got != generated {
		t.Errorf("after tags-only update and generate, Get publicKey = %q, want generated %q", got, generated)
	}
}

// TestSSHKeyPutRequiresLocation proves Azure parity: location is required on
// PUT, so a body without one is refused with 400 and nothing is created.
func TestSSHKeyPutRequiresLocation(t *testing.T) {
	ts := newKeyValidationServer(t)

	for _, body := range []string{`{"properties":{}}`, `{"location":"  ","properties":{}}`} {
		status, out := doKeyReq(t, ts, http.MethodPut, keyPath("nolocation"), body)
		if status != http.StatusBadRequest {
			t.Fatalf("PUT %s status = %d, want 400", body, status)
		}

		if errObj, _ := out["error"].(map[string]any); errObj["code"] != "LocationRequired" {
			t.Errorf("PUT %s error code = %v, want LocationRequired", body, errObj["code"])
		}

		if status, _ := doKeyReq(t, ts, http.MethodGet, keyPath("nolocation"), ""); status != http.StatusNotFound {
			t.Errorf("GET after refused PUT status = %d, want 404", status)
		}
	}

	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("withlocation"), `{"location":"westus","properties":{}}`); status != http.StatusOK {
		t.Errorf("PUT with location status = %d, want 200", status)
	}
}
