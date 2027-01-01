package vault

import (
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // RSA_OAEP_SHA_1 is an algorithm OCI defines.
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"hash"
	"maps"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Encryption algorithms.
const (
	EncryptAES256GCM     = "AES_256_GCM"
	EncryptRSAOAEPSHA1   = "RSA_OAEP_SHA_1"
	EncryptRSAOAEPSHA256 = "RSA_OAEP_SHA_256"
)

// A ciphertext is tag(1) | version OCID length(uint16 big-endian) | version
// OCID | body. The tag names the algorithm. Carrying the version lets decrypt
// find the right key after a rotation. The body is nonce | sealed bytes for
// AES-GCM and the RSA block for OAEP.
const (
	tagAES256GCM     byte = 0x01
	tagRSAOAEPSHA1   byte = 0x02
	tagRSAOAEPSHA256 byte = 0x03

	cipherHeader = 1 + 2
)

// maxAssociatedData bounds the JSON form of the associated data, which the SDK
// documents as fewer than 4096 characters.
const maxAssociatedData = 4096

// checkKeyNamed requires a crypto request to name a key its endpoint serves. A key
// that does not exist is left to the operation.
func (m *Mock) checkKeyNamed(keyID string, at driver.OCICryptoEndpoint) error {
	if err := ocierr.Required("keyId", keyID); err != nil || at.EndpointLabel == "" {
		return err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	k, ok := m.keys.Get(keyID)
	if !ok || EndpointLabel(k.VaultID) == at.EndpointLabel {
		return nil
	}

	return cerrors.Newf(cerrors.NotFound, "key %s not found in the vault this endpoint serves", keyID)
}

// Encrypt seals a plaintext: AES-GCM under an AES key, RSA-OAEP under an RSA
// one. The associated data is bound to the ciphertext.
func (m *Mock) Encrypt(_ context.Context, in *driver.OCIEncryptInput) (*driver.OCIEncryptedData, error) {
	if err := m.checkKeyNamed(in.KeyID, in.OCICryptoEndpoint); err != nil {
		return nil, err
	}

	if in.Plaintext == nil {
		return nil, required("plaintext")
	}

	aad, err := encodeAssociatedData(in.AssociatedData)
	if err != nil {
		return nil, err
	}

	ck, err := m.cryptoKeyFor(in.KeyID, in.KeyVersionID)
	if err != nil {
		return nil, err
	}

	algorithm, err := ck.cipherFor(in.Algorithm, in.KeyVersionID)
	if err != nil {
		return nil, err
	}

	ciphertext, err := ck.seal(algorithm, in.Plaintext, aad)
	if err != nil {
		return nil, err
	}

	return &driver.OCIEncryptedData{
		Ciphertext: ciphertext, KeyID: ck.keyID, KeyVersionID: ck.versionID, Algorithm: algorithm,
	}, nil
}

// Decrypt opens a ciphertext Encrypt or GenerateDataKey produced, under the key
// version it was sealed with.
func (m *Mock) Decrypt(_ context.Context, in *driver.OCIDecryptInput) (*driver.OCIDecryptedData, error) {
	if err := m.checkKeyNamed(in.KeyID, in.OCICryptoEndpoint); err != nil {
		return nil, err
	}

	if in.Ciphertext == nil {
		return nil, required("ciphertext")
	}

	aad, err := encodeAssociatedData(in.AssociatedData)
	if err != nil {
		return nil, err
	}

	ck, algorithm, body, err := m.sealingKey(in)
	if err != nil {
		return nil, err
	}

	plaintext, err := ck.open(algorithm, body, aad)
	if err != nil {
		return nil, err
	}

	return &driver.OCIDecryptedData{
		Plaintext: plaintext, KeyID: ck.keyID, KeyVersionID: ck.versionID, Algorithm: algorithm,
	}, nil
}

// sealingKey resolves the key version and algorithm that sealed a ciphertext,
// and splits off its body.
func (m *Mock) sealingKey(in *driver.OCIDecryptInput) (ck *cryptoKey, algorithm string, body []byte, err error) {
	// The key is checked first, so a request on an unusable key says so
	// whatever its ciphertext.
	if ck, err = m.cryptoKeyFor(in.KeyID, in.KeyVersionID); err != nil {
		return nil, "", nil, err
	}

	want, err := ck.cipherFor(in.Algorithm, in.KeyVersionID)
	if err != nil {
		return nil, "", nil, err
	}

	algorithm, versionID, body, ok := parseCiphertext(in.Ciphertext)
	if !ok || algorithm != want || !m.versionOf(in.KeyID, versionID) ||
		cmp.Or(in.KeyVersionID, versionID) != versionID {
		return nil, "", nil, errInvalidCiphertext()
	}

	if ck, err = m.cryptoKeyFor(in.KeyID, versionID); err != nil {
		return nil, "", nil, err
	}

	return ck, algorithm, body, nil
}

// GenerateDataKey generates an AES data encryption key and seals it under an
// AES master encryption key. Decrypt recovers it from the ciphertext.
func (m *Mock) GenerateDataKey(_ context.Context, in *driver.OCIDataKeyInput) (*driver.OCIDataKey, error) {
	if err := m.checkKeyNamed(in.KeyID, in.OCICryptoEndpoint); err != nil {
		return nil, err
	}

	if in.Shape == (driver.OCIKeyShape{}) {
		return nil, required("keyShape")
	}

	if in.IncludePlaintext == nil {
		return nil, required("includePlaintextKey")
	}

	if in.Shape.Algorithm != AlgorithmAES {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"keyShape.algorithm %q is not %s, the only one a data encryption key can have",
			in.Shape.Algorithm, AlgorithmAES)
	}

	if err := validateShape(in.Shape); err != nil {
		return nil, err
	}

	aad, err := encodeAssociatedData(in.AssociatedData)
	if err != nil {
		return nil, err
	}

	ck, err := m.cryptoKeyFor(in.KeyID, "")
	if err != nil {
		return nil, err
	}

	err = ck.requireAlgorithm("generateDataEncryptionKey", AlgorithmAES)
	if err != nil {
		return nil, err
	}

	plaintext := newAESKey(in.Shape.Length)

	ciphertext, err := ck.seal(EncryptAES256GCM, plaintext, aad)
	if err != nil {
		return nil, err
	}

	out := &driver.OCIDataKey{Ciphertext: ciphertext}
	if *in.IncludePlaintext {
		out.Plaintext = plaintext
	}

	return out, nil
}

// versionOf reports whether a key has the given version.
func (m *Mock) versionOf(keyID, versionID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, err := m.keyVersionLocked(keyID, versionID)

	return err == nil
}

// cipherFor resolves the algorithm a request encrypts or decrypts with. OCI
// requires an RSA request to name its algorithm, and its key version once the key
// has been rotated.
func (ck *cryptoKey) cipherFor(algorithm, versionID string) (string, error) {
	if ck.shape.Algorithm == AlgorithmRSA {
		if algorithm == "" {
			return "", cerrors.Newf(cerrors.InvalidArgument, "encryptionAlgorithm is required for the RSA key %s", ck.keyID)
		}

		if versionID == "" && ck.rotated {
			return "", cerrors.Newf(cerrors.InvalidArgument,
				"keyVersionId is required for the RSA key %s, which has been rotated", ck.keyID)
		}
	}

	return ck.encryptionAlgorithm(algorithm)
}

// encryptionAlgorithm resolves the algorithm to use with the key, refusing one
// its shape cannot perform. ECDSA keys only sign.
func (ck *cryptoKey) encryptionAlgorithm(asked string) (string, error) {
	var allowed []string

	switch ck.shape.Algorithm {
	case AlgorithmAES:
		allowed = []string{EncryptAES256GCM}
	case AlgorithmRSA:
		allowed = []string{EncryptRSAOAEPSHA256, EncryptRSAOAEPSHA1}
	default:
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"key %s is %s, which cannot encrypt or decrypt", ck.keyID, ck.shape.Algorithm)
	}

	if asked == "" {
		return allowed[0], nil
	}

	if !slices.Contains(allowed, asked) {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"encryptionAlgorithm %q is not one of %v for an %s key", asked, allowed, ck.shape.Algorithm)
	}

	return asked, nil
}

// seal encrypts a plaintext and prefixes the header parseCiphertext reads.
func (ck *cryptoKey) seal(algorithm string, plaintext, aad []byte) ([]byte, error) {
	if algorithm == EncryptAES256GCM {
		aead, err := ck.gcm()
		if err != nil {
			return nil, err
		}

		nonce := randomBytes(aead.NonceSize())

		return aead.Seal(append(ck.header(tagAES256GCM), nonce...), nonce, plaintext, aad), nil
	}

	key, err := ck.rsaKey()
	if err != nil {
		return nil, err
	}

	newHash, tag := oaepHash(algorithm)

	block, err := rsa.EncryptOAEP(newHash(), rand.Reader, &key.PublicKey, plaintext, aad)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "encrypt with key %s: %v", ck.keyID, err)
	}

	return append(ck.header(tag), block...), nil
}

// open decrypts the body of a ciphertext with an algorithm the key has. Every failure reads the same, so a
// caller learns nothing about why.
func (ck *cryptoKey) open(algorithm string, body, aad []byte) ([]byte, error) {
	if algorithm == EncryptAES256GCM {
		return ck.openGCM(body, aad)
	}

	key, err := ck.rsaKey()
	if err != nil {
		return nil, err
	}

	newHash, _ := oaepHash(algorithm)

	plaintext, err := rsa.DecryptOAEP(newHash(), nil, key, body, aad)
	if err != nil {
		return nil, errInvalidCiphertext()
	}

	return plaintext, nil
}

func (ck *cryptoKey) openGCM(body, aad []byte) ([]byte, error) {
	aead, err := ck.gcm()
	if err != nil {
		return nil, err
	}

	if len(body) < aead.NonceSize() {
		return nil, errInvalidCiphertext()
	}

	plaintext, err := aead.Open(nil, body[:aead.NonceSize()], body[aead.NonceSize():], aad)
	if err != nil {
		return nil, errInvalidCiphertext()
	}

	return plaintext, nil
}

func (ck *cryptoKey) gcm() (cipher.AEAD, error) {
	block, err := aes.NewCipher(ck.material)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "key version %s: %v", ck.versionID, err)
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "key version %s: %v", ck.versionID, err)
	}

	return aead, nil
}

// header starts a ciphertext sealed under the key version.
func (ck *cryptoKey) header(tag byte) []byte {
	out := make([]byte, 0, cipherHeader+len(ck.versionID))
	out = append(out, tag)
	//nolint:gosec // an OCID is far shorter than a uint16 holds.
	out = binary.BigEndian.AppendUint16(out, uint16(len(ck.versionID)))

	return append(out, ck.versionID...)
}

// parseCiphertext splits a ciphertext into the algorithm and key version that
// sealed it, and its body.
func parseCiphertext(ct []byte) (algorithm, versionID string, body []byte, ok bool) {
	if len(ct) < cipherHeader {
		return "", "", nil, false
	}

	switch ct[0] {
	case tagAES256GCM:
		algorithm = EncryptAES256GCM
	case tagRSAOAEPSHA1:
		algorithm = EncryptRSAOAEPSHA1
	case tagRSAOAEPSHA256:
		algorithm = EncryptRSAOAEPSHA256
	default:
		return "", "", nil, false
	}

	end := cipherHeader + int(binary.BigEndian.Uint16(ct[1:cipherHeader]))
	if len(ct) < end {
		return "", "", nil, false
	}

	return algorithm, string(ct[cipherHeader:end]), ct[end:], true
}

// oaepHash is the hash an RSA-OAEP algorithm uses, and its ciphertext tag.
func oaepHash(algorithm string) (newHash func() hash.Hash, tag byte) {
	if algorithm == EncryptRSAOAEPSHA1 {
		return sha1.New, tagRSAOAEPSHA1
	}

	return sha256.New, tagRSAOAEPSHA256
}

// encodeAssociatedData renders the associated data as the bytes a ciphertext is
// bound to: keys in order, every key and value length-prefixed, so two
// different maps never encode alike.
func encodeAssociatedData(data map[string]string) ([]byte, error) {
	if len(data) == 0 {
		return nil, nil
	}

	text, err := json.Marshal(data)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "associatedData: %v", err)
	}

	if len(text) >= maxAssociatedData {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"associatedData must be fewer than %d characters", maxAssociatedData)
	}

	var out []byte

	for _, k := range slices.Sorted(maps.Keys(data)) {
		for _, s := range []string{k, data[k]} {
			//nolint:gosec // bounded by maxAssociatedData above.
			out = binary.BigEndian.AppendUint32(out, uint32(len(s)))
			out = append(out, s...)
		}
	}

	return out, nil
}

func errInvalidCiphertext() error {
	return cerrors.New(cerrors.InvalidArgument,
		"the ciphertext cannot be decrypted with the given key, key version, algorithm and associated data")
}
