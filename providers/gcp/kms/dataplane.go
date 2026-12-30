package kms

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

const (
	purposeAsymmetricSign    = "ASYMMETRIC_SIGN"
	purposeAsymmetricDecrypt = "ASYMMETRIC_DECRYPT"
	purposeMAC               = "MAC"

	minRandomBytes = 8
	maxRandomBytes = 1024
)

// usableVersion returns version id of ck after checking the key purpose and
// the ENABLED state, generating and storing the key material on first use.
// Callers hold m.mu.
func (m *Mock) usableVersion(ck *cryptoKey, id string, purposes ...string) (keyVersion, error) {
	if !slices.Contains(purposes, ck.Purpose) {
		return keyVersion{}, cerrors.Newf(cerrors.FailedPrecondition,
			"%s has purpose %s; this operation requires %s", ck.Name, ck.Purpose, strings.Join(purposes, " or "))
	}

	name := versionName(ck.Name, id)

	v, ok := m.versions.Get(name)
	if !ok {
		return keyVersion{}, cerrors.Newf(cerrors.NotFound, "CryptoKeyVersion %s not found", name)
	}

	if v.State != driver.GCPStateEnabled {
		return keyVersion{}, cerrors.Newf(cerrors.FailedPrecondition,
			"%s is not enabled, current state is: %s", name, v.State)
	}

	if v.Secret == nil && v.PrivateKey == nil {
		if err := v.ensureMaterial(); err != nil {
			return keyVersion{}, err
		}

		m.versions.Set(name, v)
	}

	return v, nil
}

// usable resolves ref's version for one of purposes. Callers hold m.mu.
func (m *Mock) usable(ref *driver.GCPKeyRef, purposes ...string) (string, keyVersion, error) {
	ck, err := m.findKey(ref)
	if err != nil {
		return "", keyVersion{}, err
	}

	v, err := m.usableVersion(&ck, ref.Version, purposes...)

	return versionName(ck.Name, ref.Version), v, err
}

// signInput resolves the bytes alg signs: the raw data for Ed25519 and
// RSA_SIGN_RAW_PKCS1_*, otherwise a digest (supplied, or computed from data)
// of the algorithm's hash.
func signInput(alg string, digest *driver.GCPDigest, data []byte) ([]byte, error) {
	if alg == algEd25519 || strings.HasPrefix(alg, "RSA_SIGN_RAW_PKCS1") {
		if len(data) == 0 {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "data is required for algorithm %s", alg)
		}

		return nil, nil
	}

	hash := hashFor(alg)

	if digest == nil {
		if len(data) == 0 {
			return nil, cerrors.New(cerrors.InvalidArgument, "one of digest or data is required")
		}

		hh := hash.New()
		hh.Write(data)

		return hh.Sum(nil), nil
	}

	d := map[crypto.Hash][]byte{crypto.SHA256: digest.Sha256, crypto.SHA384: digest.Sha384, crypto.SHA512: digest.Sha512}[hash]
	if len(d) != hash.Size() {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"digest must be a %d-byte %s digest for algorithm %s", hash.Size(), hash, alg)
	}

	return d, nil
}

// AsymmetricSign signs digest or data, which are mutually exclusive, with
// ref's ASYMMETRIC_SIGN version.
func (m *Mock) AsymmetricSign(
	_ context.Context, ref *driver.GCPKeyRef, digest *driver.GCPDigest, data []byte,
) (driver.GCPCryptoResult, error) {
	if digest != nil && len(data) > 0 {
		return driver.GCPCryptoResult{}, cerrors.New(cerrors.InvalidArgument, "only one of digest and data may be supplied")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	name, v, err := m.usable(ref, purposeAsymmetricSign)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	in, err := signInput(v.Algorithm, digest, data)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	sig, err := v.sign(in, data)
	if err != nil {
		return driver.GCPCryptoResult{}, cerrors.Newf(cerrors.InvalidArgument, "sign: %v", err)
	}

	return driver.GCPCryptoResult{Name: name, ProtectionLevel: v.ProtectionLevel, Out: sig}, nil
}

// AsymmetricDecrypt opens an RSA-OAEP ciphertext with ref's ASYMMETRIC_DECRYPT
// version.
func (m *Mock) AsymmetricDecrypt(_ context.Context, ref *driver.GCPKeyRef, ct []byte) (driver.GCPCryptoResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	name, v, err := m.usable(ref, purposeAsymmetricDecrypt)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	pt, err := v.decryptOAEP(ct)

	return driver.GCPCryptoResult{Name: name, ProtectionLevel: v.ProtectionLevel, Out: pt}, err
}

// GetPublicKey returns the PEM public key of ref's asymmetric version.
func (m *Mock) GetPublicKey(_ context.Context, ref *driver.GCPKeyRef) (driver.GCPPublicKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	name, v, err := m.usable(ref, purposeAsymmetricSign, purposeAsymmetricDecrypt)
	if err != nil {
		return driver.GCPPublicKey{}, err
	}

	p, err := v.publicKeyPEM()

	return driver.GCPPublicKey{Name: name, Pem: p, Algorithm: v.Algorithm, ProtectionLevel: v.ProtectionLevel}, err
}

// MacSign returns the HMAC of data under ref's MAC version.
func (m *Mock) MacSign(_ context.Context, ref *driver.GCPKeyRef, data []byte) (driver.GCPCryptoResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	name, v, err := m.usable(ref, purposeMAC)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	return driver.GCPCryptoResult{Name: name, ProtectionLevel: v.ProtectionLevel, Out: v.mac(data)}, nil
}

// MacVerify reports whether mac is the HMAC of data under ref's MAC version.
func (m *Mock) MacVerify(ctx context.Context, ref *driver.GCPKeyRef, data, mac []byte) (driver.GCPCryptoResult, error) {
	res, err := m.MacSign(ctx, ref, data)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	res.Verified = hmac.Equal(res.Out, mac)
	res.Out = nil

	return res, nil
}

// GenerateRandomBytes returns n random bytes; real Cloud KMS allows 8 to 1024.
func (*Mock) GenerateRandomBytes(_ context.Context, n int) ([]byte, error) {
	if n < minRandomBytes || n > maxRandomBytes {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"lengthBytes must be between %d and %d", minRandomBytes, maxRandomBytes)
	}

	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "random: %v", err)
	}

	return b, nil
}

// Encrypt seals plaintext under ref's version when ref names one, or under
// the key's primary version otherwise.
func (m *Mock) Encrypt(_ context.Context, ref *driver.GCPKeyRef, plaintext, aad []byte) (driver.GCPCryptoResult, error) {
	if err := checkPayload("plaintext", plaintext); err != nil {
		return driver.GCPCryptoResult{}, err
	}

	if err := checkPayload("additionalAuthenticatedData", aad); err != nil {
		return driver.GCPCryptoResult{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ck, err := m.findKey(ref)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	id := ref.Version
	if id == "" {
		id = ck.PrimaryID
	}

	if id == "" {
		return driver.GCPCryptoResult{}, cerrors.Newf(cerrors.FailedPrecondition, "%s has no primary version", ck.Name)
	}

	v, err := m.usableVersion(&ck, id, driver.GCPPurposeEncryptDecrypt)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	ct, err := v.seal(plaintext, aad)

	return driver.GCPCryptoResult{Name: versionName(ck.Name, id), ProtectionLevel: v.ProtectionLevel, Out: ct}, err
}

// Decrypt opens a ciphertext produced by Encrypt. It uses the version id the
// ciphertext carries, so versions rotated out of primary still decrypt.
func (m *Mock) Decrypt(_ context.Context, ref *driver.GCPKeyRef, ct, aad []byte) (driver.GCPCryptoResult, error) {
	id, ok := ciphertextVersion(ct)
	if !ok {
		return driver.GCPCryptoResult{}, errInvalidCiphertext()
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ck, err := m.findKey(ref)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	if ck.Purpose == driver.GCPPurposeEncryptDecrypt && !m.versions.Has(versionName(ck.Name, id)) {
		return driver.GCPCryptoResult{}, errInvalidCiphertext()
	}

	v, err := m.usableVersion(&ck, id, driver.GCPPurposeEncryptDecrypt)
	if err != nil {
		return driver.GCPCryptoResult{}, err
	}

	pt, err := v.open(ct, aad)

	return driver.GCPCryptoResult{
		Name: versionName(ck.Name, id), ProtectionLevel: v.ProtectionLevel,
		Out: pt, UsedPrimary: id == ck.PrimaryID,
	}, err
}
