package vault_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// crypto posts to a crypto operation and returns the decoded 200 body.
func (f *fixture) crypto(op string, body map[string]any) map[string]any {
	f.t.Helper()

	w := f.do(http.MethodPost, "/20180608/"+op, body)
	require.Equal(f.t, http.StatusOK, w.Code, w.Body.String())

	return decode(f.t, w)
}

// newKeyOf creates a key of the given shape over the wire.
func (f *fixture) newKeyOf(vaultID string, shape map[string]any) map[string]any {
	f.t.Helper()

	w := f.do(http.MethodPost, "/20180608/keys?vaultId="+vaultID, map[string]any{
		"compartmentId": compartment, "displayName": "k", "keyShape": shape,
	})
	require.Equal(f.t, http.StatusOK, w.Code, w.Body.String())

	return decode(f.t, w)
}

func TestEncryptAndDecryptOverTheWire(t *testing.T) {
	f := newFixture(t)
	key := f.newKey(f.newVault())
	aad := map[string]any{"app": "billing"}

	enc := f.crypto("encrypt", map[string]any{
		"keyId": key, "plaintext": "aGVsbG8=", "associatedData": aad, "loggingContext": map[string]any{"a": "b"},
	})
	assert.Equal(t, key, enc["keyId"])
	assert.Equal(t, "AES_256_GCM", enc["encryptionAlgorithm"])

	dec := f.crypto("decrypt", map[string]any{
		"keyId": key, "ciphertext": enc["ciphertext"], "associatedData": aad,
	})
	assert.Equal(t, map[string]any{
		"plaintext": "aGVsbG8=",
		// CRC-32 of "hello" is 0x3610a686.
		"plaintextChecksum":   "907060870",
		"keyId":               key,
		"keyVersionId":        enc["keyVersionId"],
		"encryptionAlgorithm": "AES_256_GCM",
	}, dec)

	// An empty plaintext is a value, not a missing field.
	empty := f.crypto("encrypt", map[string]any{"keyId": key, "plaintext": ""})
	assert.Empty(t, f.crypto("decrypt", map[string]any{"keyId": key, "ciphertext": empty["ciphertext"]})["plaintext"])
}

func TestGenerateDataEncryptionKeyOverTheWire(t *testing.T) {
	f := newFixture(t)
	key := f.newKey(f.newVault())
	body := map[string]any{
		"keyId": key, "keyShape": map[string]any{"algorithm": "AES", "length": 32}, "includePlaintextKey": true,
	}

	full := f.crypto("generateDataEncryptionKey", body)
	dec := f.crypto("decrypt", map[string]any{"keyId": key, "ciphertext": full["ciphertext"]})
	assert.Equal(t, full["plaintext"], dec["plaintext"])
	assert.Equal(t, full["plaintextChecksum"], dec["plaintextChecksum"])

	body["includePlaintextKey"] = false
	sealed := f.crypto("generateDataEncryptionKey", body)
	assert.Len(t, sealed, 1, "only the ciphertext")
	assert.Contains(t, sealed, "ciphertext")
}

func TestSignAndVerifyOverTheWire(t *testing.T) {
	f := newFixture(t)
	key := f.newKeyOf(f.newVault(), map[string]any{"algorithm": "ECDSA", "length": 32, "curveId": "NIST_P256"})
	body := map[string]any{"keyId": key["id"], "message": "aGVsbG8=", "signingAlgorithm": "ECDSA_SHA_256"}

	signed := f.crypto("sign", body)
	assert.Equal(t, key["currentKeyVersion"], signed["keyVersionId"])
	assert.Equal(t, "ECDSA_SHA_256", signed["signingAlgorithm"])

	body["keyVersionId"] = signed["keyVersionId"]
	body["signature"] = signed["signature"]
	assert.Equal(t, map[string]any{"isSignatureValid": true}, f.crypto("verify", body))

	body["message"] = "aGVsbG8h"
	assert.Equal(t, map[string]any{"isSignatureValid": false}, f.crypto("verify", body))
}

// With a label domain set, a vault's crypto host serves only its own keys. The
// shared address still serves every vault.
func TestCryptoHostServesOnlyItsVault(t *testing.T) {
	f := newFixture(t)
	f.handler.SetEndpointDomain("kms.localhost")

	own, other := f.newVault(), f.newVault()
	key := f.newKeyOf(own, map[string]any{"algorithm": "AES", "length": 32})["id"]
	signer := f.newKeyOf(own, map[string]any{"algorithm": "ECDSA", "length": 32, "curveId": "NIST_P256"})["id"]

	hostOf := func(vaultID string) string {
		w := f.doOnHost("127.0.0.1:4571", http.MethodGet, "/20180608/vaults/"+vaultID, nil)
		require.Equal(t, http.StatusOK, w.Code)

		endpoint, _ := decode(t, w)["cryptoEndpoint"].(string)

		return strings.TrimPrefix(endpoint, "http://")
	}

	requests := map[string]map[string]any{
		"encrypt": {"keyId": key, "plaintext": "dg=="},
		"generateDataEncryptionKey": {
			"keyId": key, "keyShape": map[string]any{"algorithm": "AES", "length": 32}, "includePlaintextKey": true,
		},
		"sign": {"keyId": signer, "message": "dg==", "signingAlgorithm": "ECDSA_SHA_256"},
	}

	for host, want := range map[string]int{
		hostOf(own):                        http.StatusOK,
		"127.0.0.1:4571":                   http.StatusOK,
		hostOf(other):                      http.StatusNotFound,
		"nosuchvault-crypto.kms.localhost": http.StatusNotFound,
	} {
		for op, body := range requests {
			w := f.doOnHost(host, http.MethodPost, "/20180608/"+op, body)
			assert.Equal(t, want, w.Code, "%s on %s: %s", op, host, w.Body.String())

			if want == http.StatusNotFound {
				assert.Equal(t, fmt.Sprintf("key %v not found in the vault this endpoint serves", body["keyId"]), decode(t, w)["message"])
			}
		}
	}
}

func TestCryptoRequestErrors(t *testing.T) {
	f := newFixture(t)
	key := f.newKey(f.newVault())
	shape := map[string]any{"algorithm": "AES", "length": 32}

	complete := map[string]map[string]any{
		"encrypt": {"keyId": key, "plaintext": "dg=="},
		"decrypt": {"keyId": key, "ciphertext": f.crypto("encrypt",
			map[string]any{"keyId": key, "plaintext": "dg=="})["ciphertext"]},
		"generateDataEncryptionKey": {"keyId": key, "keyShape": shape, "includePlaintextKey": true},
		"sign":                      {"keyId": key, "message": "dg==", "signingAlgorithm": "ECDSA_SHA_256"},
		"verify": {"keyId": key, "keyVersionId": "kv", "message": "dg==", "signature": "dg==",
			"signingAlgorithm": "ECDSA_SHA_256"},
	}

	for op, body := range complete {
		for field := range body {
			t.Run(op+" without "+field, func(t *testing.T) {
				partial := maps.Clone(body)
				delete(partial, field)

				w := f.do(http.MethodPost, "/20180608/"+op, partial)
				assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), field+" is required")
			})
		}
	}

	for op, field := range map[string]string{
		"encrypt": "plaintext", "decrypt": "ciphertext", "sign": "message", "verify": "signature",
	} {
		t.Run(op+" with bad base64", func(t *testing.T) {
			bad := maps.Clone(complete[op])
			bad[field] = "not base64!"

			w := f.do(http.MethodPost, "/20180608/"+op, bad)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), field+" is not valid base64")
		})
	}

	disabled := f.do(http.MethodPost, "/20180608/keys/"+key+"/actions/disable", nil)
	require.Equal(t, http.StatusOK, disabled.Code)

	w := f.do(http.MethodPost, "/20180608/encrypt", complete["encrypt"])
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "IncorrectState", decode(t, w)["code"])

	assert.Equal(t, http.StatusMethodNotAllowed, f.do(http.MethodGet, "/20180608/encrypt", nil).Code)
	assert.Equal(t, http.StatusNotFound, f.do(http.MethodPost, "/20180608/encrypt/x", map[string]any{}).Code)

	export := f.do(http.MethodPost, "/20180608/exportKey", map[string]any{})
	assert.Equal(t, http.StatusNotImplemented, export.Code)
	assert.Contains(t, export.Body.String(), "exportKey is not emulated")
}

// TestResponsesNeverCarryKeyMaterial reads the material out of a snapshot and
// looks for it in every response about the keys that hold it.
func TestResponsesNeverCarryKeyMaterial(t *testing.T) {
	f := newFixture(t)
	vault := f.newVault()

	var bodies []string

	record := func(method, target string, body any) map[string]any {
		w := f.do(method, target, body)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		bodies = append(bodies, w.Body.String())

		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)

		return out
	}

	for _, shape := range []map[string]any{
		{"algorithm": "AES", "length": 32},
		{"algorithm": "RSA", "length": 256},
		{"algorithm": "ECDSA", "length": 32, "curveId": "NIST_P256"},
	} {
		key := record(http.MethodPost, "/20180608/keys?vaultId="+vault, map[string]any{
			"compartmentId": compartment, "displayName": "k", "keyShape": shape,
		})
		target := "/20180608/keys/" + key["id"].(string)

		version := record(http.MethodPost, target+"/keyVersions", nil)
		record(http.MethodGet, target, nil)
		record(http.MethodGet, target+"/keyVersions", nil)
		record(http.MethodGet, target+"/keyVersions/"+version["id"].(string), nil)

		algorithms := map[any]string{"AES": "AES_256_GCM", "RSA": "RSA_OAEP_SHA_256"}
		if algorithm, ok := algorithms[shape["algorithm"]]; ok {
			record(http.MethodPost, "/20180608/encrypt", map[string]any{
				"keyId": key["id"], "keyVersionId": version["id"], "encryptionAlgorithm": algorithm, "plaintext": "dg==",
			})
		}
	}

	record(http.MethodGet, "/20180608/keys?compartmentId="+compartment+"&vaultId="+vault, nil)

	snap, err := snapshottest.Take(t.Context(), f.mock, snapshot.Options{})
	require.NoError(t, err)

	found := regexp.MustCompile(`"Material":"([^"]+)"`).FindAllStringSubmatch(string(snap.State), -1)
	require.Len(t, found, 6)

	for _, body := range bodies {
		assert.NotContains(t, body, "aterial")

		for _, m := range found {
			assert.NotContains(t, body, m[1])
		}
	}
}
