package seed

import (
	"cmp"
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
	ListOCIUsers(ctx context.Context, compartmentID string) ([]iamdriver.OCIPrincipalInfo, error)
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

func applyOCIUsers(ctx context.Context, users []OCIUser, t *Target, ignoreExisting bool) error {
	d := t.OCIUsers
	compartment := cmp.Or(t.OCICompartment, ownCompartment(d))

	for i := range users {
		u := &users[i]

		id, err := ociUserID(ctx, u, compartment, d, ignoreExisting)
		if err != nil {
			return fmt.Errorf("seed oci user %q: %w", u.Name, err)
		}

		for _, key := range u.APIKeys {
			if _, err := d.UploadAPIKey(ctx, id, key); err != nil && (!ignoreExisting || !cerrors.IsAlreadyExists(err)) {
				return fmt.Errorf("seed oci user %q: API key: %w", u.Name, err)
			}
		}
	}

	return nil
}

// ownCompartment is the compartment d was built with, or empty when d does not
// say, which leaves the choice to d.
func ownCompartment(d OCIUsers) string {
	if own, ok := d.(interface{ OwnCompartment() string }); ok {
		return own.OwnCompartment()
	}

	return ""
}

// ociUserID creates u and returns its OCID. With ignoreExisting it returns that
// of the user that is there already, so a key added to the fixtures later is
// uploaded too.
func ociUserID(ctx context.Context, u *OCIUser, compartment string, d OCIUsers, ignoreExisting bool) (string, error) {
	made, err := d.CreateOCIUser(ctx, iamdriver.OCIPrincipalSpec{
		ID: u.ID, CompartmentID: compartment, Name: u.Name, Description: u.Name,
	})
	if err == nil {
		return made.ID, nil
	}

	if !ignoreExisting || !cerrors.IsAlreadyExists(err) {
		return "", err
	}

	users, listErr := d.ListOCIUsers(ctx, "")
	if listErr != nil {
		return "", listErr
	}

	for i := range users {
		if users[i].ID == u.ID || users[i].Name == u.Name {
			return users[i].ID, nil
		}
	}

	return "", err
}
