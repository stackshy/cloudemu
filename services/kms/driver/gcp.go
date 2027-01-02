package driver

import (
	"context"
	"regexp"
	"time"
)

var gcpDurationPattern = regexp.MustCompile(`^-?\d+(\.\d{1,9})?s$`)

// Cloud KMS shares no shape with AWS KMS: keys live in key rings and carry
// numbered versions, and the caller names the version. So it has its own
// interface and types here, all with the GCP prefix.

// GCPPurposeEncryptDecrypt is the only purpose whose keys carry a primary
// version (cryptoKeys.encrypt uses it).
const GCPPurposeEncryptDecrypt = "ENCRYPT_DECRYPT"

// Cloud KMS crypto key version states.
const (
	GCPStateEnabled          = "ENABLED"
	GCPStateDisabled         = "DISABLED"
	GCPStateDestroyed        = "DESTROYED"
	GCPStateDestroyScheduled = "DESTROY_SCHEDULED"
)

// GCPKeyRef addresses a key ring, crypto key or version by its path ids.
type GCPKeyRef struct {
	Project, Location, KeyRing, CryptoKey, Version string
}

// RingName is the full key ring resource name.
func (r *GCPKeyRef) RingName() string {
	return "projects/" + r.Project + "/locations/" + r.Location + "/keyRings/" + r.KeyRing
}

// KeyName is the full crypto key resource name.
func (r *GCPKeyRef) KeyName() string {
	return r.RingName() + "/cryptoKeys/" + r.CryptoKey
}

// GCPKeyRing is a Cloud KMS key ring.
type GCPKeyRing struct {
	Name       string
	CreateTime time.Time
}

// GCPCryptoKey is a Cloud KMS crypto key. Primary is filled on reads.
type GCPCryptoKey struct {
	Name                     string
	Purpose                  string
	CreateTime               time.Time
	NextRotationTime         string
	RotationPeriod           string
	ProtectionLevel          string
	Algorithm                string
	Labels                   map[string]string
	ImportOnly               bool
	DestroyScheduledDuration string
	CryptoKeyBackend         string
	Primary                  *GCPKeyVersion `json:"-"`
}

// GCPKeyVersion is a crypto key version without its key material. Name is the
// full resource name, filled on reads.
type GCPKeyVersion struct {
	Name             string `json:"-"`
	ID               string
	State            string
	ProtectionLevel  string
	Algorithm        string
	CreateTime       time.Time
	DestroyTime      string
	DestroyEventTime string
}

// GCPKeyConfig is the input for creating a crypto key.
type GCPKeyConfig struct {
	ID                       string
	Purpose                  string
	RotationPeriod           string
	NextRotationTime         string
	ProtectionLevel          string
	Algorithm                string
	Labels                   map[string]string
	ImportOnly               bool
	DestroyScheduledDuration string
	CryptoKeyBackend         string
	// SkipInitialVersion creates the key without version 1.
	SkipInitialVersion bool
}

// GCPKeyPatch is a crypto key update. Only non-nil fields are applied.
type GCPKeyPatch struct {
	Labels           *map[string]string
	RotationPeriod   *string
	NextRotationTime *string
	ProtectionLevel  *string
	Algorithm        *string
}

// GCPDigest is an asymmetricSign request digest; the field matching the
// algorithm's hash is used.
type GCPDigest struct {
	Sha256, Sha384, Sha512 []byte
}

// GCPCryptoResult is the outcome of a cryptographic operation: the version
// that did it and the bytes it produced.
type GCPCryptoResult struct {
	Name            string
	ProtectionLevel string
	Out             []byte
	// UsedPrimary is set by Decrypt when the primary version sealed the data.
	UsedPrimary bool
	// Verified is set by MacVerify when the MAC matches.
	Verified bool
}

// GCPPublicKey is a getPublicKey result.
type GCPPublicKey struct {
	Name, Pem, Algorithm, ProtectionLevel string
}

// GCPAutokeyConfig is the Autokey setting of a folder or project.
type GCPAutokeyConfig struct {
	Parent         string // "folders/{id}" or "projects/{id}"
	KeyProject     string // "projects/{id}"
	ResolutionMode string
	State          string
	Etag           string // checksum of the settings; an update may send it back
}

// CloudKMS is the cloudkms.googleapis.com v1 surface, implemented by the GCP
// provider only. A ref names the resource an operation acts on; creates and
// lists read the parent from it.
type CloudKMS interface {
	// GetAutokeyConfig returns the Autokey settings of a folder or project,
	// unset ones until they are written.
	GetAutokeyConfig(ctx context.Context, parent string) (GCPAutokeyConfig, error)
	// UpdateAutokeyConfig writes the fields of cfg that mask names.
	UpdateAutokeyConfig(ctx context.Context, cfg *GCPAutokeyConfig, mask []string) (GCPAutokeyConfig, error)
	// EffectiveAutokeyConfig returns the settings that apply to parent: its
	// own, else those of the folder above it.
	EffectiveAutokeyConfig(ctx context.Context, parent string) (GCPAutokeyConfig, error)

	CreateKeyRing(ctx context.Context, ref *GCPKeyRef) (GCPKeyRing, error)
	GetKeyRing(ctx context.Context, ref *GCPKeyRef) (GCPKeyRing, error)
	ListKeyRings(ctx context.Context, ref *GCPKeyRef) ([]GCPKeyRing, error)

	CreateCryptoKey(ctx context.Context, ref *GCPKeyRef, cfg *GCPKeyConfig) (GCPCryptoKey, error)
	GetCryptoKey(ctx context.Context, ref *GCPKeyRef) (GCPCryptoKey, error)
	ListCryptoKeys(ctx context.Context, ref *GCPKeyRef) ([]GCPCryptoKey, error)
	UpdateCryptoKey(ctx context.Context, ref *GCPKeyRef, patch *GCPKeyPatch) (GCPCryptoKey, error)
	UpdateCryptoKeyPrimaryVersion(ctx context.Context, ref *GCPKeyRef, versionID string) (GCPCryptoKey, error)

	// CreateCryptoKeyVersion adds a version in state, ENABLED when empty.
	CreateCryptoKeyVersion(ctx context.Context, ref *GCPKeyRef, state string) (GCPKeyVersion, error)
	GetCryptoKeyVersion(ctx context.Context, ref *GCPKeyRef) (GCPKeyVersion, error)
	ListCryptoKeyVersions(ctx context.Context, ref *GCPKeyRef) ([]GCPKeyVersion, error)
	// UpdateCryptoKeyVersion moves a version between ENABLED and DISABLED; an
	// empty state changes nothing.
	UpdateCryptoKeyVersion(ctx context.Context, ref *GCPKeyRef, state string) (GCPKeyVersion, error)
	DestroyCryptoKeyVersion(ctx context.Context, ref *GCPKeyRef) (GCPKeyVersion, error)
	RestoreCryptoKeyVersion(ctx context.Context, ref *GCPKeyRef) (GCPKeyVersion, error)

	// Encrypt uses the version ref names, or the key's primary version.
	Encrypt(ctx context.Context, ref *GCPKeyRef, plaintext, aad []byte) (GCPCryptoResult, error)
	Decrypt(ctx context.Context, ref *GCPKeyRef, ciphertext, aad []byte) (GCPCryptoResult, error)
	AsymmetricSign(ctx context.Context, ref *GCPKeyRef, digest *GCPDigest, data []byte) (GCPCryptoResult, error)
	AsymmetricDecrypt(ctx context.Context, ref *GCPKeyRef, ciphertext []byte) (GCPCryptoResult, error)
	GetPublicKey(ctx context.Context, ref *GCPKeyRef) (GCPPublicKey, error)
	MacSign(ctx context.Context, ref *GCPKeyRef, data []byte) (GCPCryptoResult, error)
	MacVerify(ctx context.Context, ref *GCPKeyRef, data, mac []byte) (GCPCryptoResult, error)
	GenerateRandomBytes(ctx context.Context, n int) ([]byte, error)
}

// ParseGCPDuration parses a protobuf Duration ("7776000s", "3.5s"). ok is
// false when d is not a valid seconds Duration.
func ParseGCPDuration(d string) (time.Duration, bool) {
	if !gcpDurationPattern.MatchString(d) {
		return 0, false
	}

	v, err := time.ParseDuration(d)

	return v, err == nil
}
