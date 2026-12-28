package seed

import (
	"context"
	"errors"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

var (
	errNoOCIUserDriver = errors.New("fixtures declare ociUsers but Target.OCIUsers is nil")
	errOCIUserName     = errors.New("ociUsers: name is required")
)

// OCIUser is an OCI Identity user in the tenancy, with the API keys it signs
// requests with. Under --enforce-auth it lets an OCI config file work from the
// start. ID is the user's OCID; empty makes a new one.
type OCIUser struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// APIKeys are PEM public keys.
	APIKeys []string `json:"apiKeys,omitempty"`
}

// OCIUsers is where OCI keeps its users and their API keys.
type OCIUsers interface {
	CreateOCIUser(ctx context.Context, spec iamdriver.OCIPrincipalSpec) (*iamdriver.OCIPrincipalInfo, error)
	UploadAPIKey(ctx context.Context, userID, keyPEM string) (*iamdriver.APIKeyInfo, error)
}

func validateOCIUsers(users []OCIUser, d OCIUsers) error {
	if len(users) > 0 && d == nil {
		return errNoOCIUserDriver
	}

	for i := range users {
		if users[i].Name == "" {
			return errOCIUserName
		}
	}

	return nil
}

func applyOCIUsers(ctx context.Context, users []OCIUser, d OCIUsers, ignoreExisting bool) error {
	for i := range users {
		u := &users[i]

		made, err := d.CreateOCIUser(ctx, iamdriver.OCIPrincipalSpec{ID: u.ID, Name: u.Name, Description: u.Name})
		if ignoreExisting && cerrors.IsAlreadyExists(err) {
			continue
		}

		if err != nil {
			return fmt.Errorf("seed oci user %q: %w", u.Name, err)
		}

		for _, key := range u.APIKeys {
			if _, err := d.UploadAPIKey(ctx, made.ID, key); err != nil {
				return fmt.Errorf("seed oci user %q: API key: %w", u.Name, err)
			}
		}
	}

	return nil
}
