package iam

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"

	"github.com/stackshy/cloudemu/v2/server/gcp/oauth"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	certificatePEMType    = "CERTIFICATE"
	keyOriginUserProvided = "USER_PROVIDED"

	rsa1024Bits = 1024

	keyTypeUserManaged   = "USER_MANAGED"
	keyTypeSystemManaged = "SYSTEM_MANAGED"
)

var (
	errNoKeyImporter = errors.New("the IAM driver cannot store service account key material")
)

// Option configures a Handler.
type Option func(*Handler)

// WithAccessTokens gives the handler the driver that backs
// generateAccessToken. Without it generateAccessToken answers 501.
func WithAccessTokens(d iamdriver.AccessTokens) Option {
	return func(h *Handler) { h.tokens = d }
}

var _ oauth.Directory = (*Handler)(nil)

// VerificationKeys implements oauth.Directory over the IAM driver, so the
// answer always reflects the persisted keys and the current disabled bits.
func (h *Handler) VerificationKeys(ctx context.Context, email, kid string) ([]*rsa.PublicKey, error) {
	d, ok := h.iam.(iamdriver.GCPSigningKeys)
	if !ok {
		return nil, oauth.ErrAccountNotFound
	}

	account, ok := d.SigningKeys(ctx, email)
	if !ok {
		return nil, oauth.ErrAccountNotFound
	}

	if account.Disabled {
		return nil, oauth.ErrAccountDisabled
	}

	var out []*rsa.PublicKey

	for _, k := range account.Keys {
		if kid != "" && k.ID != kid {
			continue
		}

		if k.Disabled {
			if kid != "" {
				return nil, oauth.ErrKeyDisabled
			}

			continue
		}

		if pk, ok := publicMaterial(&iamdriver.AccessKeyInfo{AccessKeyID: k.ID, SecretAccessKey: k.PrivateKey}); ok {
			out = append(out, pk.pub)
		}
	}

	if len(out) == 0 {
		return nil, oauth.ErrKeyNotFound
	}

	// Checked last: if the account was deleted or created since, the keys are
	// those of the deleted account.
	if after, ok := d.SigningKeys(ctx, email); !ok || after.AccountID != account.AccountID {
		return nil, oauth.ErrAccountNotFound
	}

	return out, nil
}

// ValidateTokenRequest implements oauth.Directory. A driver without the GCP
// operations knows no scopes and accepts any.
func (h *Handler) ValidateTokenRequest(ctx context.Context, scopes, targetAudience string) error {
	if s, ok := h.iam.(iamdriver.GCPExtras); ok {
		return s.ValidateTokenRequest(ctx, scopes, targetAudience)
	}

	return nil
}

// isDisabled reports whether the service account is disabled.
func (h *Handler) isDisabled(email string) bool {
	s, ok := h.iam.(iamdriver.GCPExtras)
	return ok && s.UserDisabled(email)
}

// privateKeyFromPEM parses a stored PKCS#8 RSA private key. It returns nil when
// the secret is not one (a key from before real key material).
func privateKeyFromPEM(secret string) *rsa.PrivateKey {
	priv, err := parsePrivateKey(secret)
	if err != nil {
		return nil
	}

	return priv
}

// parsePrivateKey decodes a stored key. The key of another algorithm is nil.
func parsePrivateKey(secret string) (*rsa.PrivateKey, error) {
	var der []byte
	if block, _ := pem.Decode([]byte(secret)); block != nil {
		der = block.Bytes
	}

	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}

	priv, _ := k.(*rsa.PrivateKey)

	return priv, nil
}

// uploadedCertificate parses the certificate stored for an uploaded key. It
// returns nil for a key that Google, or the emulator, created.
func uploadedCertificate(secret string) *x509.Certificate {
	block, _ := pem.Decode([]byte(secret))
	if block == nil || block.Type != certificatePEMType {
		return nil
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}

	return cert
}

// keyTypeOf returns the keyType of a stored key.
func keyTypeOf(secret string) string {
	if block, _ := pem.Decode([]byte(secret)); block != nil && block.Headers[iamdriver.GCPKeyTypeHeader] == keyTypeSystemManaged {
		return keyTypeSystemManaged
	}

	return keyTypeUserManaged
}

// keyAlgorithmOf returns the keyAlgorithm matching a stored key's actual RSA
// modulus size. For a record that is not a PEM key it falls back to the recorded
// algorithm header, then KEY_ALG_RSA_2048.
func keyAlgorithmOf(secret string) string {
	if priv := privateKeyFromPEM(secret); priv != nil {
		if priv.N.BitLen() == rsa1024Bits {
			return iamdriver.GCPKeyAlgRSA1024
		}

		return iamdriver.GCPKeyAlgRSA2048
	}

	if block, _ := pem.Decode([]byte(secret)); block != nil && block.Headers[iamdriver.GCPKeyAlgorithmHeader] != "" {
		return block.Headers[iamdriver.GCPKeyAlgorithmHeader]
	}

	return iamdriver.GCPKeyAlgRSA2048
}

// mintKey makes an RSA key and stores it in the driver as the service
// account's key, labeled with algorithm. It returns the driver record and the
// PEM private key for the client, which carries no headers.
func (h *Handler) mintKey(ctx context.Context, email, algorithm, keyType string) (*iamdriver.AccessKeyInfo, string, error) {
	importer, ok := h.iam.(iamdriver.AccessKeyImporter)
	maker, makes := h.iam.(iamdriver.GCPKeyMaker)

	if !ok || !makes {
		return nil, "", errNoKeyImporter
	}

	keyID, privPEM, stored, err := maker.NewServiceAccountKeyMaterial(algorithm, keyType)
	if err != nil {
		return nil, "", err
	}

	if importErr := importer.ImportAccessKey(ctx, email, keyID, stored); importErr != nil {
		return nil, "", importErr
	}

	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return nil, "", err
	}

	k, err := maker.CreatedServiceAccountKey(keys, keyID)
	if err != nil {
		return nil, "", err
	}

	return k, privPEM, nil
}
