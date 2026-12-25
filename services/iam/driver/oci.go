package driver

import (
	"context"
	"crypto/rsa"
)

// APIKeyInfo is an OCI API signing key. KeyID is "<tenancy OCID>/<user
// OCID>/<fingerprint>", the keyId a request signature names.
type APIKeyInfo struct {
	KeyID          string
	Fingerprint    string
	KeyValue       string
	UserID         string
	TimeCreated    string
	LifecycleState string
}

// OCIAPIKeys is an optional capability: the API signing keys of OCI users.
// They are the public halves of the RSA key pairs a user signs OCI requests
// with, which the portable interface has no place for. providers/oci/identity
// implements it; the OCI wire handler serves it and the OCI authenticate stage
// looks signatures up through it.
type OCIAPIKeys interface {
	// UploadAPIKey adds the PEM public key keyPEM to user userID.
	UploadAPIKey(ctx context.Context, userID, keyPEM string) (*APIKeyInfo, error)
	// ListAPIKeys lists the API keys of user userID.
	ListAPIKeys(ctx context.Context, userID string) ([]APIKeyInfo, error)
	// DeleteAPIKey deletes the API key of user userID with this fingerprint.
	DeleteAPIKey(ctx context.Context, userID, fingerprint string) error
	// SigningKey returns the public key of the active API key keyID names.
	// It is false when no user of this tenancy holds that key.
	SigningKey(ctx context.Context, keyID string) (*rsa.PublicKey, bool)
}
