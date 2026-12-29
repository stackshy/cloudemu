package driver

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// The kinds and algorithms of a GCP service account key.
const (
	GCPKeyUserManaged   = "USER_MANAGED"
	GCPKeySystemManaged = "SYSTEM_MANAGED"

	GCPKeyFileJSON   = "TYPE_GOOGLE_CREDENTIALS_FILE"
	GCPKeyAlgRSA2048 = "KEY_ALG_RSA_2048"
	GCPKeyAlgRSA1024 = "KEY_ALG_RSA_1024"
)

// CheckGCPAccountProject refuses a service account project does not own. An empty
// owner is an account without a project.
func CheckGCPAccountProject(owner, project string) error {
	if owner == "" || owner == project {
		return nil
	}

	return cerrors.New(cerrors.NotFound, "Unknown service account")
}

// GCPCredentialRules is an optional capability: the rules of GCP on service
// account keys, signatures and access tokens. The caller makes and uses the key
// material.
type GCPCredentialRules interface {
	// NewKeyAlgorithmGCP checks a request for a key and returns the algorithm to
	// record.
	NewKeyAlgorithmGCP(ctx context.Context, fileType, algorithm string) (string, error)
	// CheckKeyTypesGCP checks the keyTypes filter of a key list.
	CheckKeyTypesGCP(ctx context.Context, types []string) error
	FindAccessKeyGCP(ctx context.Context, account, keyID string) (*AccessKeyInfo, error)
	// CheckKeyChangeGCP refuses to disable or enable a Google-managed key.
	// SetAccessKeyDisabled can, to stand for a key Google took out of use.
	CheckKeyChangeGCP(ctx context.Context, account, keyID string) error

	// CheckAccountEnabledGCP refuses a disabled account.
	CheckAccountEnabledGCP(ctx context.Context, account string) error
	CheckKeyEnabledGCP(ctx context.Context, keyID string) error
	// CheckJWTClaimsGCP checks the claims signJwt is asked to sign.
	CheckJWTClaimsGCP(ctx context.Context, payload string) error
	// TokenLifetimeGCP checks a request for an access token of account and returns
	// how long the token lives. An empty lifetime is the default of an hour.
	TokenLifetimeGCP(ctx context.Context, account, lifetime string, scopes []string) (time.Duration, error)
}
