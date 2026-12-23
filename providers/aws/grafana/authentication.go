package grafana

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// UpdateWorkspaceAuthentication replaces the workspace's authentication
// providers and, when one is supplied, its SAML configuration. Dropping SAML
// from the providers drops the configuration with it.
func (m *Mock) UpdateWorkspaceAuthentication(_ context.Context, in *driver.UpdateAuthenticationInput) (*driver.Workspace, error) {
	if err := validateAuthProviders(in.AuthenticationProviders); err != nil {
		return nil, err
	}

	usesSaml := slices.Contains(in.AuthenticationProviders, driver.AuthSAML)

	if in.SamlConfiguration != nil {
		if !usesSaml {
			return nil, validation("samlConfiguration", "samlConfiguration needs SAML in authenticationProviders")
		}

		if err := validateSaml(in.SamlConfiguration); err != nil {
			return nil, err
		}
	}

	return m.changeWorkspace(in.ID, "", func(w *driver.Workspace) error {
		w.AuthenticationProviders = copyStrings(in.AuthenticationProviders)

		switch {
		case !usesSaml:
			w.SamlConfiguration = nil
			w.SamlConfigurationStatus = driver.SamlNotConfigured
		case in.SamlConfiguration != nil:
			w.SamlConfiguration = copySaml(in.SamlConfiguration)
			w.SamlConfigurationStatus = driver.SamlConfigured
		}

		return nil
	})
}

// DescribeWorkspaceAuthentication returns a copy of the workspace whose
// authentication providers and samlConfigurationStatus the caller reads.
func (m *Mock) DescribeWorkspaceAuthentication(_ context.Context, id string) (*driver.Workspace, error) {
	return m.DescribeWorkspace(context.Background(), id)
}
