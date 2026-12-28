package secretsmanager

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// PutResourcePolicy attaches (or replaces) the JSON resource-based policy on a
// secret, the write path Terraform's aws_secretsmanager_secret_policy uses. The
// BlockPublicPolicy check lives in the wire layer, which rejects a public policy
// before calling this. A secret scheduled for deletion is rejected.
func (m *Mock) PutResourcePolicy(_ context.Context, name, policy string) (*driver.SecretInfo, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	var out *driver.SecretInfo

	err := m.editSecret(sd, func(cur *secretData) error {
		if !cur.deletedAt.IsZero() {
			return errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
		}

		cur.resourcePolicy = policy
		m.touch(cur)
		info := cur.info

		out = &info

		return nil
	})

	return out, err
}

// GetResourcePolicy returns the secret's metadata and its resource policy JSON
// (empty when none is set). It reads leniently so DescribeSecret-style reads
// keep working; only a missing secret is a NotFound.
func (m *Mock) GetResourcePolicy(_ context.Context, name string) (*driver.SecretInfo, string, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, "", errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	info := sd.info

	return &info, sd.resourcePolicy, nil
}

// DeleteResourcePolicy clears the secret's resource policy. A secret scheduled
// for deletion is rejected.
func (m *Mock) DeleteResourcePolicy(_ context.Context, name string) (*driver.SecretInfo, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	var out *driver.SecretInfo

	err := m.editSecret(sd, func(cur *secretData) error {
		if !cur.deletedAt.IsZero() {
			return errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
		}

		cur.resourcePolicy = ""
		m.touch(cur)
		info := cur.info

		out = &info

		return nil
	})

	return out, err
}
