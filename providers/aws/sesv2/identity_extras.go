package sesv2

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/sesv2/driver"
)

// CreateEmailIdentityPolicy attaches a resource policy to an identity.
func (m *Mock) CreateEmailIdentityPolicy(_ context.Context, identity, policyName, policy string) error {
	if _, err := m.getIdentity(identity); err != nil {
		return err
	}

	return m.editIdentity(identity, func(id *driver.Identity) error {
		if _, ok := id.Policies[policyName]; ok {
			return cerrors.Newf(cerrors.AlreadyExists, "policy %q already exists", policyName)
		}

		if id.Policies == nil {
			id.Policies = make(map[string]string)
		}

		id.Policies[policyName] = policy

		return nil
	})
}

// GetEmailIdentityPolicies returns all policies on an identity.
func (m *Mock) GetEmailIdentityPolicies(_ context.Context, identity string) (map[string]string, error) {
	d, err := m.getIdentity(identity)
	if err != nil {
		return nil, err
	}

	out := make(map[string]string, len(d.id.Policies))
	for k, v := range d.id.Policies {
		out[k] = v
	}

	return out, nil
}

// UpdateEmailIdentityPolicy replaces a policy on an identity.
func (m *Mock) UpdateEmailIdentityPolicy(_ context.Context, identity, policyName, policy string) error {
	if _, err := m.getIdentity(identity); err != nil {
		return err
	}

	return m.editIdentity(identity, func(id *driver.Identity) error {
		if id.Policies == nil {
			id.Policies = make(map[string]string)
		}

		id.Policies[policyName] = policy

		return nil
	})
}

// DeleteEmailIdentityPolicy removes a policy from an identity.
func (m *Mock) DeleteEmailIdentityPolicy(_ context.Context, identity, policyName string) error {
	if _, err := m.getIdentity(identity); err != nil {
		return err
	}

	return m.editIdentity(identity, func(id *driver.Identity) error {
		delete(id.Policies, policyName)

		return nil
	})
}

// PutEmailIdentityConfigurationSetAttributes sets the identity's config set.
func (m *Mock) PutEmailIdentityConfigurationSetAttributes(_ context.Context, identity, configSet string) error {
	if _, err := m.getIdentity(identity); err != nil {
		return err
	}

	if configSet != "" && !m.configSetExists(configSet) {
		return errConfigSetNotFound(configSet)
	}

	return m.editIdentity(identity, func(id *driver.Identity) error {
		id.ConfigurationSetName = configSet

		return nil
	})
}

// PutEmailIdentityDkimSigningAttributes sets the DKIM origin and returns tokens.
func (m *Mock) PutEmailIdentityDkimSigningAttributes(_ context.Context, identity, origin string) ([]string, error) {
	if origin == "" {
		origin = driver.DkimOriginAWSSES
	}

	tokens, err := dkimTokens()
	if err != nil {
		return nil, err
	}

	err = m.editIdentity(identity, func(id *driver.Identity) error {
		id.DkimSigningOrigin = origin
		id.DkimStatus = driver.StatusSuccess

		id.DkimTokens = append([]string(nil), tokens...)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return tokens, nil
}

// PutEmailIdentityFeedbackAttributes toggles feedback forwarding.
func (m *Mock) PutEmailIdentityFeedbackAttributes(_ context.Context, identity string, forwardingEnabled bool) error {
	if _, err := m.getIdentity(identity); err != nil {
		return err
	}

	return m.editIdentity(identity, func(id *driver.Identity) error {
		id.FeedbackForwardingStatus = forwardingEnabled

		return nil
	})
}
