package vault

import (
	"context"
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
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

var (
	aesShape  = driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 32}
	rsaShape  = driver.OCIKeyShape{Algorithm: AlgorithmRSA, Length: 256}
	p256Shape = driver.OCIKeyShape{Algorithm: AlgorithmECDSA, Length: 32, CurveID: CurveP256}
)

// newKeyOf creates a key of the given shape in a vault of its own.
func newKeyOf(t *testing.T, m *Mock, shape driver.OCIKeyShape) *driver.OCIKeyInfo {
	t.Helper()

	ctx := t.Context()
	v, err := m.CreateVault(ctx, &driver.OCIVaultSpec{CompartmentID: testCompartment, DisplayName: "v"})
	require.NoError(t, err)

	k, err := m.CreateKey(ctx, &driver.OCIKeySpec{
		CompartmentID: testCompartment, VaultID: v.ID, DisplayName: "k", Shape: shape,
	})
	require.NoError(t, err)

	return k
}

// seal encrypts under the key's current version. An RSA request names what OCI
// requires it to.
func seal(t *testing.T, m *Mock, keyID, text string) *driver.OCIEncryptedData {
	t.Helper()

	ctx := t.Context()
	k, err := m.GetKey(ctx, keyID)
	require.NoError(t, err)

	in := &driver.OCIEncryptInput{KeyID: keyID, Plaintext: []byte(text)}
	if k.Shape.Algorithm == AlgorithmRSA {
		in.Algorithm, in.KeyVersionID = EncryptRSAOAEPSHA256, k.CurrentKeyVersion
	}

	out, err := m.Encrypt(ctx, in)
	require.NoError(t, err)

	return out
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	ctx := t.Context()
	aad := map[string]string{"app": "billing", "env": "prod"}

	tests := []struct {
		name      string
		shape     driver.OCIKeyShape
		algorithm string
		want      string
	}{
		{"AES-128", driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 16}, "", EncryptAES256GCM},
		{"AES-192", driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 24}, "", EncryptAES256GCM},
		{"AES-256 named", aesShape, EncryptAES256GCM, EncryptAES256GCM},
		{"RSA SHA-256", rsaShape, EncryptRSAOAEPSHA256, EncryptRSAOAEPSHA256},
		{"RSA SHA-1", rsaShape, EncryptRSAOAEPSHA1, EncryptRSAOAEPSHA1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()
			k := newKeyOf(t, m, tc.shape)

			enc, err := m.Encrypt(ctx, &driver.OCIEncryptInput{
				KeyID: k.ID, Algorithm: tc.algorithm, Plaintext: []byte("hello"), AssociatedData: aad,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.want, enc.Algorithm)
			assert.Equal(t, k.CurrentKeyVersion, enc.KeyVersionID)
			assert.NotContains(t, string(enc.Ciphertext), "hello")

			dec, err := m.Decrypt(ctx, &driver.OCIDecryptInput{
				KeyID: k.ID, Algorithm: tc.algorithm, Ciphertext: enc.Ciphertext, AssociatedData: aad,
			})
			require.NoError(t, err)
			assert.Equal(t, "hello", string(dec.Plaintext))
			assert.Equal(t, tc.want, dec.Algorithm)
			assert.Equal(t, k.CurrentKeyVersion, dec.KeyVersionID)

			for name, other := range map[string]map[string]string{
				"missing": nil, "changed": {"app": "billing", "env": "dev"},
			} {
				_, err = m.Decrypt(ctx, &driver.OCIDecryptInput{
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
	ctx := t.Context()

	for _, shape := range []driver.OCIKeyShape{aesShape, rsaShape} {
		t.Run(shape.Algorithm, func(t *testing.T) {
			m := newTestMock()
			k := newKeyOf(t, m, shape)
			old := seal(t, m, k.ID, "before")

			rotated, err := m.CreateKeyVersion(ctx, k.ID)
			require.NoError(t, err)

			dec, err := m.Decrypt(ctx, &driver.OCIDecryptInput{
				KeyID: k.ID, KeyVersionID: old.KeyVersionID, Algorithm: old.Algorithm, Ciphertext: old.Ciphertext,
			})
			require.NoError(t, err)
			assert.Equal(t, "before", string(dec.Plaintext))
			assert.Equal(t, k.CurrentKeyVersion, dec.KeyVersionID)

			assert.Equal(t, rotated.ID, seal(t, m, k.ID, "after").KeyVersionID)

			// An earlier version can still be named to encrypt with.
			pinned, err := m.Encrypt(ctx, &driver.OCIEncryptInput{
				KeyID: k.ID, KeyVersionID: k.CurrentKeyVersion, Algorithm: old.Algorithm, Plaintext: []byte("x"),
			})
			require.NoError(t, err)
			assert.Equal(t, k.CurrentKeyVersion, pinned.KeyVersionID)

			_, err = m.Decrypt(ctx, &driver.OCIDecryptInput{
				KeyID: k.ID, KeyVersionID: rotated.ID, Algorithm: old.Algorithm, Ciphertext: old.Ciphertext,
			})
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "a version other than the ciphertext's")
		})
	}
}

// OCI's encrypt and decrypt guides require --encryption-algorithm with an RSA
// key, and --key-version-id once it has been rotated. An AES key needs neither.
func TestRSANeedsItsAlgorithmAndVersion(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	k, aesKey := newKeyOf(t, m, rsaShape), newKeyOf(t, m, aesShape)
	sealed, aesSealed := seal(t, m, k.ID, "x"), seal(t, m, aesKey.ID, "x")

	try := func(algorithm, versionID string) (encErr, decErr error) {
		_, encErr = m.Encrypt(ctx, &driver.OCIEncryptInput{
			KeyID: k.ID, Algorithm: algorithm, KeyVersionID: versionID, Plaintext: []byte("x"),
		})
		_, decErr = m.Decrypt(ctx, &driver.OCIDecryptInput{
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
		_, err := m.CreateKeyVersion(ctx, id)
		require.NoError(t, err)
	}

	encErr, decErr = try(EncryptRSAOAEPSHA256, "")
	requireRefused("keyVersionId", encErr, decErr)

	encErr, decErr = try("", sealed.KeyVersionID)
	requireRefused("encryptionAlgorithm", encErr, decErr)

	encErr, decErr = try(EncryptRSAOAEPSHA256, sealed.KeyVersionID)
	require.NoError(t, encErr)
	require.NoError(t, decErr)

	_, err := m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: aesKey.ID, Ciphertext: aesSealed.Ciphertext})
	require.NoError(t, err)
}

func TestDecryptRejectsBadCiphertext(t *testing.T) {
	ctx := t.Context()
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
			_, err := m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: k.ID, Ciphertext: ct})
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "%v", err)
		})
	}

	// The tag of an RSA ciphertext does not open the other hash, nor GCM.
	sealed := seal(t, m, rsaKey.ID, "x").Ciphertext
	for _, tag := range []byte{tagAES256GCM, tagRSAOAEPSHA1} {
		_, err := m.Decrypt(ctx, &driver.OCIDecryptInput{
			KeyID: rsaKey.ID, Algorithm: EncryptRSAOAEPSHA256, Ciphertext: append([]byte{tag}, sealed[1:]...),
		})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err))
	}

	_, err := m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: rsaKey.ID, Algorithm: EncryptRSAOAEPSHA1, Ciphertext: sealed})
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "an algorithm other than the ciphertext's")
}

func TestEncryptRejections(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	aesKey := newKeyOf(t, m, aesShape)
	rsaKey := newKeyOf(t, m, rsaShape)
	ecKey := newKeyOf(t, m, p256Shape)

	x := []byte("x")

	tests := []struct {
		name string
		in   driver.OCIEncryptInput
		want cerrors.Code
	}{
		{"unknown key", driver.OCIEncryptInput{KeyID: "ocid1.key.nope", Plaintext: x}, cerrors.NotFound},
		{"another key's version", driver.OCIEncryptInput{KeyID: aesKey.ID, KeyVersionID: rsaKey.CurrentKeyVersion, Plaintext: x},
			cerrors.NotFound},
		{"ECDSA key", driver.OCIEncryptInput{KeyID: ecKey.ID, Plaintext: x}, cerrors.InvalidArgument},
		{"RSA algorithm on AES", driver.OCIEncryptInput{KeyID: aesKey.ID, Algorithm: EncryptRSAOAEPSHA256, Plaintext: x},
			cerrors.InvalidArgument},
		{"AES algorithm on RSA", driver.OCIEncryptInput{KeyID: rsaKey.ID, Algorithm: EncryptAES256GCM, Plaintext: x}, cerrors.InvalidArgument},
		{"unknown algorithm", driver.OCIEncryptInput{KeyID: aesKey.ID, Algorithm: "ROT13", Plaintext: x}, cerrors.InvalidArgument},
		{"too long for RSA", driver.OCIEncryptInput{
			KeyID: rsaKey.ID, Algorithm: EncryptRSAOAEPSHA256, Plaintext: make([]byte, 256),
		}, cerrors.InvalidArgument},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.Encrypt(ctx, &tc.in)
			assert.Equal(t, tc.want, cerrors.GetCode(err), "%v", err)
		})
	}
}

func TestGenerateDataKey(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	k := newKeyOf(t, m, aesShape)
	aad := map[string]string{"file": "1"}

	for _, length := range []int{16, 24, 32} {
		dk, err := m.GenerateDataKey(ctx, &driver.OCIDataKeyInput{
			KeyID: k.ID, Shape: driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: length}, AssociatedData: aad,
			IncludePlaintext: ptr(true),
		})
		require.NoError(t, err)
		assert.Len(t, dk.Plaintext, length)

		dec, err := m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: k.ID, Ciphertext: dk.Ciphertext, AssociatedData: aad})
		require.NoError(t, err)
		assert.Equal(t, dk.Plaintext, dec.Plaintext)
	}

	for name, in := range map[string]driver.OCIDataKeyInput{
		"bad length":   {KeyID: k.ID, Shape: driver.OCIKeyShape{Algorithm: AlgorithmAES, Length: 17}},
		"RSA data key": {KeyID: k.ID, Shape: rsaShape},
		"RSA master":   {KeyID: newKeyOf(t, m, rsaShape).ID, Shape: aesShape},
	} {
		in.IncludePlaintext = ptr(true)

		_, err := m.GenerateDataKey(ctx, &in)
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), name)
	}
}

func TestSignAndVerify(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	message := []byte("pay 10")

	keys := map[string][]*driver.OCIKeyInfo{
		AlgorithmRSA: {newKeyOf(t, m, rsaShape)},
		AlgorithmECDSA: {
			newKeyOf(t, m, p256Shape),
			newKeyOf(t, m, driver.OCIKeyShape{Algorithm: AlgorithmECDSA, Length: 48, CurveID: CurveP384}),
			newKeyOf(t, m, driver.OCIKeyShape{Algorithm: AlgorithmECDSA, Length: 66, CurveID: CurveP521}),
		},
	}

	for name, alg := range signingAlgorithms {
		for _, k := range keys[alg.keyAlgorithm] {
			t.Run(name+"/"+k.Shape.CurveID, func(t *testing.T) {
				signed, err := m.Sign(ctx, &driver.OCISignInput{KeyID: k.ID, Algorithm: name, Message: message})
				require.NoError(t, err)
				assert.Equal(t, k.CurrentKeyVersion, signed.KeyVersionID)

				check := func(message []byte, kind string) bool {
					ok, err := m.Verify(ctx, &driver.OCISignInput{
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
	ctx := t.Context()
	m := newTestMock()
	rsaKey := newKeyOf(t, m, rsaShape)
	digest := sha256.Sum256([]byte("m"))
	long := sha512.Sum512([]byte("m"))

	const alg = "SHA_256_RSA_PKCS_PSS"

	tests := map[string]driver.OCISignInput{
		"AES key":           {KeyID: newKeyOf(t, m, aesShape).ID, Algorithm: alg},
		"ECDSA alg on RSA":  {KeyID: rsaKey.ID, Algorithm: "ECDSA_SHA_256"},
		"unknown algorithm": {KeyID: rsaKey.ID, Algorithm: "MD5"},
		"message type":      {KeyID: rsaKey.ID, Algorithm: alg, MessageType: "HASH"},
		"raw too long":      {KeyID: rsaKey.ID, Algorithm: alg, Message: make([]byte, maxMessageBytes+1)},
		"wrong digest size": {KeyID: rsaKey.ID, Algorithm: alg, MessageType: MessageTypeDigest, Message: long[:]},
	}

	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := m.Sign(ctx, &in)
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "%v", err)
		})
	}

	in := &driver.OCISignInput{KeyID: rsaKey.ID, Algorithm: alg, MessageType: MessageTypeDigest, Message: digest[:]}
	_, err := m.Verify(ctx, in, nil)
	assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), "verify needs a key version")

	in.KeyVersionID = rsaKey.CurrentKeyVersion
	ok, err := m.Verify(ctx, in, []byte("junk"))
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestVerifyAfterRotationNeedsTheSigningVersion(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	k := newKeyOf(t, m, p256Shape)
	in := &driver.OCISignInput{KeyID: k.ID, Algorithm: "ECDSA_SHA_256", Message: []byte("m")}

	signed, err := m.Sign(ctx, in)
	require.NoError(t, err)

	rotated, err := m.CreateKeyVersion(ctx, k.ID)
	require.NoError(t, err)

	for version, want := range map[string]bool{signed.KeyVersionID: true, rotated.ID: false} {
		in.KeyVersionID = version
		ok, err := m.Verify(ctx, in, signed.Signature)
		require.NoError(t, err)
		assert.Equal(t, want, ok)
	}
}

// cryptoCalls runs every crypto operation the key's algorithm has.
func cryptoCalls(m *Mock, k *driver.OCIKeyInfo, sealed []byte) map[string]error {
	ctx := context.Background()
	out := map[string]error{}

	if k.Shape.Algorithm == AlgorithmAES {
		_, out["encrypt"] = m.Encrypt(ctx, &driver.OCIEncryptInput{KeyID: k.ID, Plaintext: []byte("x")})
		_, out["decrypt"] = m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: k.ID, Ciphertext: sealed})
		_, out["generate"] = m.GenerateDataKey(ctx, &driver.OCIDataKeyInput{
			KeyID: k.ID, Shape: aesShape, IncludePlaintext: ptr(false),
		})

		return out
	}

	in := &driver.OCISignInput{
		KeyID: k.ID, KeyVersionID: k.CurrentKeyVersion, Algorithm: "ECDSA_SHA_256", Message: []byte("x"),
	}
	_, out["sign"] = m.Sign(ctx, in)
	_, out["verify"] = m.Verify(ctx, in, []byte("not a signature"))

	return out
}

func TestCryptoNeedsAUsableKey(t *testing.T) {
	ctx := t.Context()
	blocks := map[string]func(*testing.T, *Mock, *driver.OCIKeyInfo){
		"disabled": func(t *testing.T, m *Mock, k *driver.OCIKeyInfo) {
			_, err := m.DisableKey(ctx, k.ID, "")
			require.NoError(t, err)
		},
		"key pending deletion": func(t *testing.T, m *Mock, k *driver.OCIKeyInfo) {
			_, err := m.ScheduleKeyDeletion(ctx, k.ID, "", "")
			require.NoError(t, err)
		},
		"vault pending deletion": func(t *testing.T, m *Mock, k *driver.OCIKeyInfo) {
			_, err := m.ScheduleVaultDeletion(ctx, k.VaultID, "", "")
			require.NoError(t, err)
		},
		"key restored in a pending vault": func(t *testing.T, m *Mock, k *driver.OCIKeyInfo) {
			_, err := m.ScheduleVaultDeletion(ctx, k.VaultID, "", "")
			require.NoError(t, err)
			_, err = m.CancelKeyDeletion(ctx, k.ID, "")
			require.NoError(t, err)
		},
	}

	for name, block := range blocks {
		for _, shape := range []driver.OCIKeyShape{aesShape, p256Shape} {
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
	ctx := t.Context()
	m := newTestMock()
	k := newKeyOf(t, m, aesShape)
	old := seal(t, m, k.ID, "x").Ciphertext

	_, err := m.CreateKeyVersion(ctx, k.ID)
	require.NoError(t, err)
	_, err = m.ScheduleKeyVersionDeletion(ctx, k.ID, k.CurrentKeyVersion, "", "")
	require.NoError(t, err)

	_, err = m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: k.ID, Ciphertext: old})
	assert.Equal(t, cerrors.FailedPrecondition, cerrors.GetCode(err))

	_, err = m.CancelKeyVersionDeletion(ctx, k.ID, k.CurrentKeyVersion, "")
	require.NoError(t, err)

	_, err = m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: k.ID, Ciphertext: old})
	require.NoError(t, err)
}

func TestCreateKeyChecksTheCurveAgainstTheLength(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	v, err := m.CreateVault(ctx, &driver.OCIVaultSpec{CompartmentID: testCompartment, DisplayName: "v"})
	require.NoError(t, err)

	for _, curve := range []string{CurveP384, "secp256k1"} {
		_, err = m.CreateKey(ctx, &driver.OCIKeySpec{
			VaultID: v.ID, DisplayName: "k", Shape: driver.OCIKeyShape{Algorithm: AlgorithmECDSA, Length: 32, CurveID: curve},
		})
		assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(err), curve)
	}
}

func TestSnapshotKeepsKeyMaterial(t *testing.T) {
	ctx := t.Context()
	src := newTestMock()
	aesKey, ecKey, rsaKey := newKeyOf(t, src, aesShape), newKeyOf(t, src, p256Shape), newKeyOf(t, src, rsaShape)
	old, wrapped := seal(t, src, aesKey.ID, "before"), seal(t, src, rsaKey.ID, "wrapped")

	_, err := src.CreateKeyVersion(ctx, aesKey.ID)
	require.NoError(t, err)

	in := &driver.OCISignInput{KeyID: ecKey.ID, Algorithm: "ECDSA_SHA_256", Message: []byte("m")}
	signed, err := src.Sign(ctx, in)
	require.NoError(t, err)

	data, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(t.Context(), data))

	for keyID, enc := range map[string]*driver.OCIEncryptedData{aesKey.ID: old, rsaKey.ID: wrapped} {
		_, err = dst.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: keyID, Algorithm: enc.Algorithm, Ciphertext: enc.Ciphertext})
		require.NoError(t, err)
	}

	in.KeyVersionID = signed.KeyVersionID
	ok, err := dst.Verify(ctx, in, signed.Signature)
	require.NoError(t, err)
	assert.True(t, ok)
}

// TestConcurrentCryptoAndRotation encrypts and decrypts while the key rotates,
// is disabled and enabled, and is snapshotted. Every ciphertext must open once
// the key is usable again.
func TestConcurrentCryptoAndRotation(t *testing.T) {
	ctx := t.Context()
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
				enc, err := m.Encrypt(ctx, &driver.OCIEncryptInput{KeyID: k.ID, Plaintext: []byte("x")})
				if !assert.True(t, allowed(err), "%v", err) || err != nil {
					continue
				}

				_, err = m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: k.ID, Ciphertext: enc.Ciphertext})
				assert.True(t, allowed(err), "%v", err)

				mu.Lock()
				sealed = append(sealed, enc.Ciphertext)
				mu.Unlock()
			}
		})
	}

	wg.Go(func() {
		for range rounds {
			_, err := m.CreateKeyVersion(ctx, k.ID)
			assert.True(t, allowed(err), "%v", err)
			_, err = snapshottest.Take(t.Context(), m, snapshot.Options{})
			assert.NoError(t, err)
		}
	})

	wg.Go(func() {
		for range rounds {
			_, err := m.DisableKey(ctx, k.ID, "")
			assert.NoError(t, err)
			_, err = m.EnableKey(ctx, k.ID, "")
			assert.NoError(t, err)
		}
	})

	wg.Wait()

	for _, ct := range sealed {
		_, err := m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: k.ID, Ciphertext: ct})
		require.NoError(t, err)
	}
}

// TestInfoNeverCarriesMaterial checks what the mock reports about keys and
// versions against the material it holds.
func TestInfoNeverCarriesMaterial(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	k := newKeyOf(t, m, aesShape)

	versions, err := m.ListKeyVersions(ctx, k.ID)
	require.NoError(t, err)

	info, err := json.Marshal([]any{k, versions})
	require.NoError(t, err)

	kv, ok := m.keyVersions.Get(k.CurrentKeyVersion)
	require.True(t, ok)
	require.Len(t, kv.Material, 32)
	assert.NotContains(t, string(info), base64.StdEncoding.EncodeToString(kv.Material))
}

// A vault's own crypto endpoint serves its keys only, and says so before any
// other check.
func TestCryptoEndpointOfAnotherVault(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	aes, ecdsa := newKeyOf(t, m, aesShape), newKeyOf(t, m, driver.OCIKeyShape{Algorithm: AlgorithmECDSA, Length: 32, CurveID: "NIST_P256"})
	own := driver.OCICryptoEndpoint{EndpointLabel: EndpointLabel(aes.VaultID)}

	_, err := m.Encrypt(ctx, &driver.OCIEncryptInput{KeyID: aes.ID, Plaintext: []byte("x"), OCICryptoEndpoint: own})
	require.NoError(t, err)

	other := driver.OCICryptoEndpoint{EndpointLabel: "othervault"}
	calls := map[string]func(at driver.OCICryptoEndpoint, key string) error{
		"encrypt": func(at driver.OCICryptoEndpoint, key string) error {
			_, err := m.Encrypt(ctx, &driver.OCIEncryptInput{KeyID: key, OCICryptoEndpoint: at})
			return err
		},
		"decrypt": func(at driver.OCICryptoEndpoint, key string) error {
			_, err := m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: key, OCICryptoEndpoint: at})
			return err
		},
		"generate": func(at driver.OCICryptoEndpoint, key string) error {
			_, err := m.GenerateDataKey(ctx, &driver.OCIDataKeyInput{KeyID: key, OCICryptoEndpoint: at})
			return err
		},
		"sign": func(at driver.OCICryptoEndpoint, key string) error {
			_, err := m.Sign(ctx, &driver.OCISignInput{KeyID: key, OCICryptoEndpoint: at})
			return err
		},
		"verify": func(at driver.OCICryptoEndpoint, key string) error {
			_, err := m.Verify(ctx, &driver.OCISignInput{KeyID: key, OCICryptoEndpoint: at}, nil)
			return err
		},
	}

	for name, call := range calls {
		key := aes.ID
		if name == "sign" || name == "verify" {
			key = ecdsa.ID
		}

		assert.Equal(t, "key "+key+" not found in the vault this endpoint serves", cerrors.Message(call(other, key)), name)
		assert.NotContains(t, cerrors.Message(call(other, "none")), "this endpoint serves", name)
	}
}
