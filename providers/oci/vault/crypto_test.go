package vault

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

var (
	aesShape  = KeyShape{Algorithm: AlgorithmAES, Length: 32}
	rsaShape  = KeyShape{Algorithm: AlgorithmRSA, Length: 256}
	p256Shape = KeyShape{Algorithm: AlgorithmECDSA, Length: 32, CurveID: CurveP256}
)

// newKeyOf creates a key of the given shape in a vault of its own.
func newKeyOf(t *testing.T, m *Mock, shape KeyShape) *KeyInfo {
	t.Helper()

	v, err := m.CreateVault(&VaultSpec{CompartmentID: testCompartment, DisplayName: "v"})
	require.NoError(t, err)

	k, err := m.CreateKey(&KeySpec{
		CompartmentID: testCompartment, VaultID: v.ID, DisplayName: "k", Shape: shape,
	})
	require.NoError(t, err)

	return k
}

// seal encrypts under the key's current version. An RSA request names what OCI
// requires it to.
func seal(t *testing.T, m *Mock, keyID, text string) *EncryptedData {
	t.Helper()

	k, err := m.GetKey(keyID)
	require.NoError(t, err)

	in := &EncryptInput{KeyID: keyID, Plaintext: []byte(text)}
	if k.Shape.Algorithm == AlgorithmRSA {
		in.Algorithm, in.KeyVersionID = EncryptRSAOAEPSHA256, k.CurrentKeyVersion
	}

	out, err := m.Encrypt(in)
	require.NoError(t, err)

	return out
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	aad := map[string]string{"app": "billing", "env": "prod"}

	tests := []struct {
		name      string
		shape     KeyShape
		algorithm string
		want      string
	}{
		{"AES-128", KeyShape{Algorithm: AlgorithmAES, Length: 16}, "", EncryptAES256GCM},
		{"AES-192", KeyShape{Algorithm: AlgorithmAES, Length: 24}, "", EncryptAES256GCM},
		{"AES-256 named", aesShape, EncryptAES256GCM, EncryptAES256GCM},
		{"RSA SHA-256", rsaShape, EncryptRSAOAEPSHA256, EncryptRSAOAEPSHA256},
		{"RSA SHA-1", rsaShape, EncryptRSAOAEPSHA1, EncryptRSAOAEPSHA1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			k := newKeyOf(t, m, tc.shape)

			enc, err := m.Encrypt(&EncryptInput{
				KeyID: k.ID, Algorithm: tc.algorithm, Plaintext: []byte("hello"), AssociatedData: aad,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.want, enc.Algorithm)
			assert.Equal(t, k.CurrentKeyVersion, enc.KeyVersionID)
			assert.NotContains(t, string(enc.Ciphertext), "hello")

			dec, err := m.Decrypt(&DecryptInput{
				KeyID: k.ID, Algorithm: tc.algorithm, Ciphertext: enc.Ciphertext, AssociatedData: aad,
			})
			require.NoError(t, err)
			assert.Equal(t, "hello", string(dec.Plaintext))
			assert.Equal(t, tc.want, dec.Algorithm)
			assert.Equal(t, k.CurrentKeyVersion, dec.KeyVersionID)

			for name, other := range map[string]map[string]string{
				"missing": nil, "changed": {"app": "billing", "env": "dev"},
			} {
				_, err = m.Decrypt(&DecryptInput{
					KeyID: k.ID, Algorithm: tc.algorithm, Ciphertext: enc.Ciphertext, AssociatedData: other,
				})
				assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), name)
			}
		})
	}
}

func TestAssociatedDataEncoding(t *testing.T) {
	a, err := encodeAssociatedData(map[string]string{"a": "bc"})
	require.NoError(t, err)

	b, err := encodeAssociatedData(map[string]string{"ab": "c"})
	require.NoError(t, err)
	assert.NotEqual(t, a, b)

	_, err = encodeAssociatedData(map[string]string{"a": strings.Repeat("x", maxAssociatedData)})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
}

func TestDecryptAfterRotation(t *testing.T) {
	for _, shape := range []KeyShape{aesShape, rsaShape} {
		t.Run(shape.Algorithm, func(t *testing.T) {
			m := newTestMock()
			k := newKeyOf(t, m, shape)
			old := seal(t, m, k.ID, "before")

			rotated, err := m.CreateKeyVersion(k.ID)
			require.NoError(t, err)

			dec, err := m.Decrypt(&DecryptInput{
				KeyID: k.ID, KeyVersionID: old.KeyVersionID, Algorithm: old.Algorithm, Ciphertext: old.Ciphertext,
			})
			require.NoError(t, err)
			assert.Equal(t, "before", string(dec.Plaintext))
			assert.Equal(t, k.CurrentKeyVersion, dec.KeyVersionID)

			assert.Equal(t, rotated.ID, seal(t, m, k.ID, "after").KeyVersionID)

			// An earlier version can still be named to encrypt with.
			pinned, err := m.Encrypt(&EncryptInput{
				KeyID: k.ID, KeyVersionID: k.CurrentKeyVersion, Algorithm: old.Algorithm, Plaintext: []byte("x"),
			})
			require.NoError(t, err)
			assert.Equal(t, k.CurrentKeyVersion, pinned.KeyVersionID)

			_, err = m.Decrypt(&DecryptInput{
				KeyID: k.ID, KeyVersionID: rotated.ID, Algorithm: old.Algorithm, Ciphertext: old.Ciphertext,
			})
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "a version other than the ciphertext's")
		})
	}
}

// OCI's encrypt and decrypt guides require --encryption-algorithm with an RSA
// key, and --key-version-id once it has been rotated. An AES key needs neither.
func TestRSANeedsItsAlgorithmAndVersion(t *testing.T) {
	m := newTestMock()
	k, aesKey := newKeyOf(t, m, rsaShape), newKeyOf(t, m, aesShape)
	sealed, aesSealed := seal(t, m, k.ID, "x"), seal(t, m, aesKey.ID, "x")

	try := func(algorithm, versionID string) (encErr, decErr error) {
		_, encErr = m.Encrypt(&EncryptInput{
			KeyID: k.ID, Algorithm: algorithm, KeyVersionID: versionID, Plaintext: []byte("x"),
		})
		_, decErr = m.Decrypt(&DecryptInput{
			KeyID: k.ID, Algorithm: algorithm, KeyVersionID: versionID, Ciphertext: sealed.Ciphertext,
		})

		return encErr, decErr
	}

	requireRefused := func(field string, errs ...error) {
		t.Helper()

		for _, err := range errs {
			require.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
			require.ErrorContains(t, err, field+" is required")
		}
	}

	encErr, decErr := try("", "")
	requireRefused("encryptionAlgorithm", encErr, decErr)

	encErr, decErr = try(EncryptRSAOAEPSHA256, "")
	require.NoError(t, encErr, "never rotated, so the version can be left out")
	require.NoError(t, decErr)

	for _, id := range []string{k.ID, aesKey.ID} {
		_, err := m.CreateKeyVersion(id)
		require.NoError(t, err)
	}

	encErr, decErr = try(EncryptRSAOAEPSHA256, "")
	requireRefused("keyVersionId", encErr, decErr)

	encErr, decErr = try("", sealed.KeyVersionID)
	requireRefused("encryptionAlgorithm", encErr, decErr)

	encErr, decErr = try(EncryptRSAOAEPSHA256, sealed.KeyVersionID)
	require.NoError(t, encErr)
	require.NoError(t, decErr)

	_, err := m.Decrypt(&DecryptInput{KeyID: aesKey.ID, Ciphertext: aesSealed.Ciphertext})
	require.NoError(t, err)
}

func TestDecryptRejectsBadCiphertext(t *testing.T) {
	m := newTestMock()
	k := newKeyOf(t, m, aesShape)
	rsaKey := newKeyOf(t, m, rsaShape)
	good := seal(t, m, k.ID, "hello").Ciphertext

	flip := func(i int) []byte {
		out := append([]byte(nil), good...)
		out[i] ^= 1

		return out
	}

	headerEnd := cipherHeader + len(k.CurrentKeyVersion)

	tests := map[string][]byte{
		"empty":             nil,
		"garbage":           []byte("not a ciphertext"),
		"header only":       good[:headerEnd],
		"truncated version": good[:headerEnd-1],
		"unknown tag":       append([]byte{0x7f}, good[1:]...),
		"tag of RSA":        append([]byte{tagRSAOAEPSHA256}, good[1:]...),
		"version altered":   flip(headerEnd - 1),
		"nonce altered":     flip(headerEnd),
		"body altered":      flip(len(good) - 1),
		"another key's":     seal(t, m, newKeyOf(t, m, aesShape).ID, "x").Ciphertext,
		"an RSA key's":      seal(t, m, rsaKey.ID, "x").Ciphertext,
	}

	for name, ct := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := m.Decrypt(&DecryptInput{KeyID: k.ID, Ciphertext: ct})
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "%v", err)
		})
	}

	// The tag of an RSA ciphertext does not open the other hash, nor GCM.
	sealed := seal(t, m, rsaKey.ID, "x").Ciphertext
	for _, tag := range []byte{tagAES256GCM, tagRSAOAEPSHA1} {
		_, err := m.Decrypt(&DecryptInput{
			KeyID: rsaKey.ID, Algorithm: EncryptRSAOAEPSHA256, Ciphertext: append([]byte{tag}, sealed[1:]...),
		})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
	}

	_, err := m.Decrypt(&DecryptInput{KeyID: rsaKey.ID, Algorithm: EncryptRSAOAEPSHA1, Ciphertext: sealed})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "an algorithm other than the ciphertext's")
}

func TestEncryptRejections(t *testing.T) {
	m := newTestMock()
	aesKey := newKeyOf(t, m, aesShape)
	rsaKey := newKeyOf(t, m, rsaShape)
	ecKey := newKeyOf(t, m, p256Shape)

	tests := []struct {
		name string
		in   EncryptInput
		want cerrors.Code
	}{
		{"unknown key", EncryptInput{KeyID: "ocid1.key.nope"}, cerrors.NotFound},
		{"another key's version", EncryptInput{KeyID: aesKey.ID, KeyVersionID: rsaKey.CurrentKeyVersion}, cerrors.NotFound},
		{"ECDSA key", EncryptInput{KeyID: ecKey.ID}, cerrors.InvalidArgument},
		{"RSA algorithm on AES", EncryptInput{KeyID: aesKey.ID, Algorithm: EncryptRSAOAEPSHA256}, cerrors.InvalidArgument},
		{"AES algorithm on RSA", EncryptInput{KeyID: rsaKey.ID, Algorithm: EncryptAES256GCM}, cerrors.InvalidArgument},
		{"unknown algorithm", EncryptInput{KeyID: aesKey.ID, Algorithm: "ROT13"}, cerrors.InvalidArgument},
		{"too long for RSA", EncryptInput{KeyID: rsaKey.ID, Algorithm: EncryptRSAOAEPSHA256, Plaintext: make([]byte, 256)}, cerrors.InvalidArgument},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.Encrypt(&tc.in)
			assert.Equal(t, tc.want, cerrors.GetCode(err), "%v", err)
		})
	}
}

func TestGenerateDataKey(t *testing.T) {
	m := newTestMock()
	k := newKeyOf(t, m, aesShape)
	aad := map[string]string{"file": "1"}

	for _, length := range []int{16, 24, 32} {
		dk, err := m.GenerateDataKey(&DataKeyInput{
			KeyID: k.ID, Shape: KeyShape{Algorithm: AlgorithmAES, Length: length}, AssociatedData: aad,
		})
		require.NoError(t, err)
		assert.Len(t, dk.Plaintext, length)

		dec, err := m.Decrypt(&DecryptInput{KeyID: k.ID, Ciphertext: dk.Ciphertext, AssociatedData: aad})
		require.NoError(t, err)
		assert.Equal(t, dk.Plaintext, dec.Plaintext)
	}

	for name, in := range map[string]DataKeyInput{
		"bad length":   {KeyID: k.ID, Shape: KeyShape{Algorithm: AlgorithmAES, Length: 17}},
		"RSA data key": {KeyID: k.ID, Shape: rsaShape},
		"RSA master":   {KeyID: newKeyOf(t, m, rsaShape).ID, Shape: aesShape},
	} {
		_, err := m.GenerateDataKey(&in)
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), name)
	}
}

func TestSignAndVerify(t *testing.T) {
	m := newTestMock()
	message := []byte("pay 10")

	keys := map[string][]*KeyInfo{
		AlgorithmRSA: {newKeyOf(t, m, rsaShape)},
		AlgorithmECDSA: {
			newKeyOf(t, m, p256Shape),
			newKeyOf(t, m, KeyShape{Algorithm: AlgorithmECDSA, Length: 48, CurveID: CurveP384}),
			newKeyOf(t, m, KeyShape{Algorithm: AlgorithmECDSA, Length: 66, CurveID: CurveP521}),
		},
	}

	for name, alg := range signingAlgorithms {
		for _, k := range keys[alg.keyAlgorithm] {
			t.Run(name+"/"+k.Shape.CurveID, func(t *testing.T) {
				signed, err := m.Sign(&SignInput{KeyID: k.ID, Algorithm: name, Message: message})
				require.NoError(t, err)
				assert.Equal(t, k.CurrentKeyVersion, signed.KeyVersionID)

				check := func(message []byte, kind string) bool {
					ok, err := m.Verify(&SignInput{
						KeyID: k.ID, KeyVersionID: signed.KeyVersionID, Algorithm: name, MessageType: kind, Message: message,
					}, signed.Signature)
					require.NoError(t, err)

					return ok
				}

				h := alg.hash.New()
				h.Write(message)

				assert.True(t, check(message, MessageTypeRaw))
				assert.True(t, check(h.Sum(nil), MessageTypeDigest))
				assert.False(t, check([]byte("pay 99"), ""))
			})
		}
	}
}

func TestSignRejections(t *testing.T) {
	m := newTestMock()
	rsaKey := newKeyOf(t, m, rsaShape)
	digest := sha256.Sum256([]byte("m"))
	long := sha512.Sum512([]byte("m"))

	const alg = "SHA_256_RSA_PKCS_PSS"

	tests := map[string]SignInput{
		"AES key":           {KeyID: newKeyOf(t, m, aesShape).ID, Algorithm: alg},
		"ECDSA alg on RSA":  {KeyID: rsaKey.ID, Algorithm: "ECDSA_SHA_256"},
		"unknown algorithm": {KeyID: rsaKey.ID, Algorithm: "MD5"},
		"message type":      {KeyID: rsaKey.ID, Algorithm: alg, MessageType: "HASH"},
		"raw too long":      {KeyID: rsaKey.ID, Algorithm: alg, Message: make([]byte, maxMessageBytes+1)},
		"wrong digest size": {KeyID: rsaKey.ID, Algorithm: alg, MessageType: MessageTypeDigest, Message: long[:]},
	}

	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := m.Sign(&in)
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "%v", err)
		})
	}

	in := &SignInput{KeyID: rsaKey.ID, Algorithm: alg, MessageType: MessageTypeDigest, Message: digest[:]}
	_, err := m.Verify(in, nil)
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "verify needs a key version")

	in.KeyVersionID = rsaKey.CurrentKeyVersion
	ok, err := m.Verify(in, []byte("junk"))
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestVerifyAfterRotationNeedsTheSigningVersion(t *testing.T) {
	m := newTestMock()
	k := newKeyOf(t, m, p256Shape)
	in := &SignInput{KeyID: k.ID, Algorithm: "ECDSA_SHA_256", Message: []byte("m")}

	signed, err := m.Sign(in)
	require.NoError(t, err)

	rotated, err := m.CreateKeyVersion(k.ID)
	require.NoError(t, err)

	for version, want := range map[string]bool{signed.KeyVersionID: true, rotated.ID: false} {
		in.KeyVersionID = version
		ok, err := m.Verify(in, signed.Signature)
		require.NoError(t, err)
		assert.Equal(t, want, ok)
	}
}

// cryptoCalls runs every crypto operation the key's algorithm has.
func cryptoCalls(m *Mock, k *KeyInfo, sealed []byte) map[string]error {
	out := map[string]error{}

	if k.Shape.Algorithm == AlgorithmAES {
		_, out["encrypt"] = m.Encrypt(&EncryptInput{KeyID: k.ID, Plaintext: []byte("x")})
		_, out["decrypt"] = m.Decrypt(&DecryptInput{KeyID: k.ID, Ciphertext: sealed})
		_, out["generate"] = m.GenerateDataKey(&DataKeyInput{KeyID: k.ID, Shape: aesShape})

		return out
	}

	in := &SignInput{KeyID: k.ID, KeyVersionID: k.CurrentKeyVersion, Algorithm: "ECDSA_SHA_256"}
	_, out["sign"] = m.Sign(in)
	_, out["verify"] = m.Verify(in, sealed)

	return out
}

func TestCryptoNeedsAUsableKey(t *testing.T) {
	blocks := map[string]func(*testing.T, *Mock, *KeyInfo){
		"disabled": func(t *testing.T, m *Mock, k *KeyInfo) {
			_, err := m.DisableKey(k.ID, "")
			require.NoError(t, err)
		},
		"key pending deletion": func(t *testing.T, m *Mock, k *KeyInfo) {
			_, err := m.ScheduleKeyDeletion(k.ID, "", "")
			require.NoError(t, err)
		},
		"vault pending deletion": func(t *testing.T, m *Mock, k *KeyInfo) {
			_, err := m.ScheduleVaultDeletion(k.VaultID, "", "")
			require.NoError(t, err)
		},
		"key restored in a pending vault": func(t *testing.T, m *Mock, k *KeyInfo) {
			_, err := m.ScheduleVaultDeletion(k.VaultID, "", "")
			require.NoError(t, err)
			_, err = m.CancelKeyDeletion(k.ID, "")
			require.NoError(t, err)
		},
	}

	for name, block := range blocks {
		for _, shape := range []KeyShape{aesShape, p256Shape} {
			t.Run(name+"/"+shape.Algorithm, func(t *testing.T) {
				m := newTestMock()
				k := newKeyOf(t, m, shape)

				var sealed []byte
				if shape == aesShape {
					sealed = seal(t, m, k.ID, "x").Ciphertext
				}

				for op, err := range cryptoCalls(m, k, sealed) {
					require.NoError(t, err, op)
				}

				block(t, m, k)

				for op, err := range cryptoCalls(m, k, sealed) {
					assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err), op)
				}
			})
		}
	}
}

func TestCryptoRefusesAVersionPendingDeletion(t *testing.T) {
	m := newTestMock()
	k := newKeyOf(t, m, aesShape)
	old := seal(t, m, k.ID, "x").Ciphertext

	_, err := m.CreateKeyVersion(k.ID)
	require.NoError(t, err)
	_, err = m.ScheduleKeyVersionDeletion(k.ID, k.CurrentKeyVersion, "", "")
	require.NoError(t, err)

	_, err = m.Decrypt(&DecryptInput{KeyID: k.ID, Ciphertext: old})
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	_, err = m.CancelKeyVersionDeletion(k.ID, k.CurrentKeyVersion, "")
	require.NoError(t, err)

	_, err = m.Decrypt(&DecryptInput{KeyID: k.ID, Ciphertext: old})
	require.NoError(t, err)
}

func TestCreateKeyChecksTheCurveAgainstTheLength(t *testing.T) {
	m := newTestMock()
	v, err := m.CreateVault(&VaultSpec{CompartmentID: testCompartment, DisplayName: "v"})
	require.NoError(t, err)

	for _, curve := range []string{CurveP384, "secp256k1"} {
		_, err = m.CreateKey(&KeySpec{
			VaultID: v.ID, DisplayName: "k", Shape: KeyShape{Algorithm: AlgorithmECDSA, Length: 32, CurveID: curve},
		})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), curve)
	}
}

// A snapshot from before the curve was checked can name one its length does not
// give. The restored key reports the curve it signs with.
func TestRestoreCorrectsAMismatchedCurve(t *testing.T) {
	src := newTestMock()
	k := newKeyOf(t, src, p256Shape)

	stored, _ := src.keys.Get(k.ID)
	stored.Shape.CurveID = CurveP384

	data, err := src.Snapshot(t.Context(), false)
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(t.Context(), data))

	got, err := dst.GetKey(k.ID)
	require.NoError(t, err)
	assert.Equal(t, p256Shape, got.Shape)
	assert.Equal(t, k.Etag, got.Etag)
}

func TestSnapshotKeepsKeyMaterial(t *testing.T) {
	src := newTestMock()
	aesKey, ecKey, rsaKey := newKeyOf(t, src, aesShape), newKeyOf(t, src, p256Shape), newKeyOf(t, src, rsaShape)
	old, wrapped := seal(t, src, aesKey.ID, "before"), seal(t, src, rsaKey.ID, "wrapped")

	_, err := src.CreateKeyVersion(aesKey.ID)
	require.NoError(t, err)

	in := &SignInput{KeyID: ecKey.ID, Algorithm: "ECDSA_SHA_256", Message: []byte("m")}
	signed, err := src.Sign(in)
	require.NoError(t, err)

	data, err := src.Snapshot(t.Context(), false)
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(t.Context(), data))

	for keyID, enc := range map[string]*EncryptedData{aesKey.ID: old, rsaKey.ID: wrapped} {
		_, err = dst.Decrypt(&DecryptInput{KeyID: keyID, Algorithm: enc.Algorithm, Ciphertext: enc.Ciphertext})
		require.NoError(t, err)
	}

	in.KeyVersionID = signed.KeyVersionID
	ok, err := dst.Verify(in, signed.Signature)
	require.NoError(t, err)
	assert.True(t, ok)
}

// withoutMaterial rewrites a snapshot as one taken before key versions held
// material.
func withoutMaterial(t *testing.T, data json.RawMessage) json.RawMessage {
	t.Helper()

	var doc any
	require.NoError(t, json.Unmarshal(data, &doc))
	dropFields(doc, "Material")

	out, err := json.Marshal(doc)
	require.NoError(t, err)
	require.NotContains(t, string(out), `"Material"`)

	return out
}

// TestOlderSnapshotGainsStableMaterial restores keys with no material and uses
// them from several goroutines at once: all must see one key, which a further
// snapshot keeps.
func TestOlderSnapshotGainsStableMaterial(t *testing.T) {
	src := newTestMock()
	keys := []*KeyInfo{newKeyOf(t, src, aesShape), newKeyOf(t, src, rsaShape)}

	data, err := src.Snapshot(t.Context(), false)
	require.NoError(t, err)

	mid := newTestMock()
	require.NoError(t, mid.Restore(t.Context(), withoutMaterial(t, data)))

	const callers = 4

	for _, k := range keys {
		sealed := make([][]byte, callers)
		algorithm := map[string]string{
			AlgorithmAES: EncryptAES256GCM, AlgorithmRSA: EncryptRSAOAEPSHA256,
		}[k.Shape.Algorithm]

		var wg sync.WaitGroup

		for i := range callers {
			wg.Go(func() {
				enc, err := mid.Encrypt(&EncryptInput{KeyID: k.ID, Algorithm: algorithm, Plaintext: []byte("x")})
				if assert.NoError(t, err) {
					sealed[i] = enc.Ciphertext
				}
			})
		}

		wg.Wait()

		data, err = mid.Snapshot(t.Context(), false)
		require.NoError(t, err)

		dst := newTestMock()
		require.NoError(t, dst.Restore(t.Context(), data))

		for _, m := range []*Mock{mid, dst} {
			for _, ct := range sealed {
				_, err = m.Decrypt(&DecryptInput{KeyID: k.ID, Algorithm: algorithm, Ciphertext: ct})
				require.NoError(t, err)
			}
		}
	}
}

// TestConcurrentCryptoAndRotation encrypts and decrypts while the key rotates,
// is disabled and enabled, and is snapshotted. Every ciphertext must open once
// the key is usable again.
func TestConcurrentCryptoAndRotation(t *testing.T) {
	m := newTestMock()
	k := newKeyOf(t, m, aesShape)

	const rounds = 50

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		sealed [][]byte
	)

	allowed := func(err error) bool {
		return err == nil || cerrors.GetCode(err) == cerrors.FailedPrecondition
	}

	for range 4 {
		wg.Go(func() {
			for range rounds {
				enc, err := m.Encrypt(&EncryptInput{KeyID: k.ID, Plaintext: []byte("x")})
				if !assert.True(t, allowed(err), "%v", err) || err != nil {
					continue
				}

				_, err = m.Decrypt(&DecryptInput{KeyID: k.ID, Ciphertext: enc.Ciphertext})
				assert.True(t, allowed(err), "%v", err)

				mu.Lock()
				sealed = append(sealed, enc.Ciphertext)
				mu.Unlock()
			}
		})
	}

	wg.Go(func() {
		for range rounds {
			_, err := m.CreateKeyVersion(k.ID)
			assert.True(t, allowed(err), "%v", err)
			_, err = m.Snapshot(t.Context(), false)
			assert.NoError(t, err)
		}
	})

	wg.Go(func() {
		for range rounds {
			_, err := m.DisableKey(k.ID, "")
			assert.NoError(t, err)
			_, err = m.EnableKey(k.ID, "")
			assert.NoError(t, err)
		}
	})

	wg.Wait()

	for _, ct := range sealed {
		_, err := m.Decrypt(&DecryptInput{KeyID: k.ID, Ciphertext: ct})
		require.NoError(t, err)
	}
}

// TestInfoNeverCarriesMaterial checks what the mock reports about keys and
// versions against the material it holds.
func TestInfoNeverCarriesMaterial(t *testing.T) {
	m := newTestMock()
	k := newKeyOf(t, m, aesShape)

	versions, err := m.ListKeyVersions(k.ID)
	require.NoError(t, err)

	info, err := json.Marshal([]any{k, versions})
	require.NoError(t, err)

	kv, ok := m.keyVersions.Get(k.CurrentKeyVersion)
	require.True(t, ok)
	require.Len(t, kv.Material, 32)
	assert.NotContains(t, string(info), base64.StdEncoding.EncodeToString(kv.Material))
}
