package sshpublickeys_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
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

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines,
		SSHPublicKeys:   cloudP.VirtualMachines,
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
	// such a key is not refused.
	if status, _ := doKeyReq(t, ts, http.MethodPut, keyPath("nokey"), `{"location":"eastus"}`); status != http.StatusOK {
		t.Fatalf("PUT without publicKey status = %d, want 200", status)
	}

	if status, _ := doKeyReq(t, ts, http.MethodPatch, keyPath("nokey"), `{"tags":{"team":"infra"}}`); status != http.StatusOK {
		t.Fatalf("tags-only PATCH status = %d, want 200", status)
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
