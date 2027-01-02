package iam

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

var _ driver.GCPCredentialRules = (*Mock)(nil)

const (
	// maxJwtLifetime is how far in the future signJwt accepts an exp claim.
	maxJwtLifetime = 12 * time.Hour
	// maxTokenLifetime is the longest lifetime generateAccessToken grants.
	maxTokenLifetime = time.Hour
)

// NewKeyAlgorithmGCP implements driver.GCPCredentialRules. KEY_ALG_RSA_1024 is
// refused, because the key material is always 2048-bit and a key must not be
// reported with an algorithm it does not have.
func (*Mock) NewKeyAlgorithmGCP(_ context.Context, fileType, algorithm string) (string, error) {
	if !slices.Contains([]string{"", "TYPE_UNSPECIFIED", driver.GCPKeyFileJSON}, fileType) {
		return "", cerrors.New(cerrors.InvalidArgument, "Invalid value for privateKeyType: "+fileType)
	}

	switch algorithm {
	case "", keyAlgUnspecified, driver.GCPKeyAlgRSA2048:
		return driver.GCPKeyAlgRSA2048, nil
	case driver.GCPKeyAlgRSA1024:
		return "", cerrors.New(cerrors.Unimplemented,
			"cloudemu does not issue 1024-bit RSA keys (KEY_ALG_RSA_1024); use KEY_ALG_RSA_2048")
	}

	return "", cerrors.New(cerrors.InvalidArgument, "Invalid value for keyAlgorithm: "+algorithm)
}

// CheckKeyTypesGCP implements driver.GCPCredentialRules.
func (*Mock) CheckKeyTypesGCP(_ context.Context, types []string) error {
	for i, t := range types {
		if (t != driver.GCPKeyUserManaged && t != driver.GCPKeySystemManaged) || slices.Contains(types[:i], t) {
			return cerrors.New(cerrors.InvalidArgument, "Invalid value for keyTypes: "+t)
		}
	}

	return nil
}

// FindAccessKeyGCP implements driver.GCPCredentialRules.
func (m *Mock) FindAccessKeyGCP(ctx context.Context, account, keyID string) (*driver.AccessKeyInfo, error) {
	keys, err := m.ListAccessKeys(ctx, account)
	if err != nil {
		return nil, err
	}

	for i := range keys {
		if keys[i].AccessKeyID == keyID {
			return &keys[i], nil
		}
	}

	return nil, cerrors.New(cerrors.NotFound, "service account key "+keyID+" not found")
}

// CheckKeyChangeGCP implements driver.GCPCredentialRules. A missing key passes:
// the change itself answers for it.
func (m *Mock) CheckKeyChangeGCP(ctx context.Context, account, keyID string) error {
	if _, err := m.ListAccessKeys(ctx, account); err != nil {
		return err
	}

	if ak, ok := m.accessKeys.Get(keyID); ok && ak.UserName == account {
		return checkKeyDelete(ak)
	}

	return nil
}

// CheckAccountEnabledGCP implements driver.GCPCredentialRules.
func (m *Mock) CheckAccountEnabledGCP(_ context.Context, account string) error {
	if m.UserDisabled(account) {
		return cerrors.New(cerrors.FailedPrecondition, "Service account "+account+" is disabled.")
	}

	return nil
}

// CheckKeyEnabledGCP implements driver.GCPCredentialRules.
func (m *Mock) CheckKeyEnabledGCP(_ context.Context, keyID string) error {
	if m.AccessKeyDisabled(keyID) {
		return cerrors.New(cerrors.FailedPrecondition, "The signing key is disabled.")
	}

	return nil
}

// CheckJWTClaimsGCP implements driver.GCPCredentialRules. The payload must be a
// JSON object, and exp, when present, an integer timestamp that is not in the
// past and at most 12 hours ahead.
func (m *Mock) CheckJWTClaimsGCP(_ context.Context, payload string) error {
	var claims map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &claims); err != nil || claims == nil {
		return cerrors.New(cerrors.InvalidArgument, "The payload must be a serialized JSON object that contains a JWT Claims Set.")
	}

	raw, ok := claims["exp"]
	if !ok {
		return nil
	}

	exp, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return cerrors.New(cerrors.InvalidArgument, "The exp claim must be an integer timestamp.")
	}

	now := m.opts.Clock.Now()
	if exp < now.Unix() || exp > now.Add(maxJwtLifetime).Unix() {
		return cerrors.New(cerrors.InvalidArgument,
			"The exp claim must not be in the past and must be no more than 12 hours in the future.")
	}

	return nil
}

// TokenLifetimeGCP implements driver.GCPCredentialRules. A missing account is a
// denied permission, as in iamcredentials.googleapis.com.
func (m *Mock) TokenLifetimeGCP(ctx context.Context, account, lifetime string, scopes []string) (time.Duration, error) {
	d := maxTokenLifetime

	if lifetime != "" {
		var err error
		if d, err = time.ParseDuration(lifetime); err != nil || d <= 0 || d > maxTokenLifetime {
			return 0, cerrors.New(cerrors.InvalidArgument, "Invalid lifetime: the maximum is 3600s, with the default 3600s.")
		}
	}

	if len(scopes) == 0 {
		return 0, cerrors.New(cerrors.InvalidArgument, "Request contains an invalid argument.")
	}

	if !m.users.Has(account) {
		return 0, cerrors.New(cerrors.PermissionDenied,
			"Permission 'iam.serviceAccounts.getAccessToken' denied on resource (or it may not exist).")
	}

	if err := m.CheckAccountEnabledGCP(ctx, account); err != nil {
		return d, err
	}

	// Last, so that a missing or disabled account is still what gets reported.
	return d, validateScopes(scopes)
}
