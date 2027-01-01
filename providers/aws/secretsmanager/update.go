package secretsmanager

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// UpdateSecret updates a secret's description and, when value is non-nil,
// stores it as a new AWSCURRENT version (SecretsManager UpdateSecret semantics:
// SecretString/SecretBinary are optional). An empty description leaves the
// existing one unchanged. It returns the created version's id (empty when no
// value change created a version), which UpdateSecret echoes to the caller.
func (m *Mock) UpdateSecret(ctx context.Context, name, description string, value []byte) (*driver.SecretInfo, string, error) {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return nil, "", errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	if !sd.deletedAt.IsZero() {
		return nil, "", errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
	}

	// KMS runs before the edit, outside the store's lock.
	var (
		stored    []byte
		versionID string
	)

	if value != nil {
		var err error
		if stored, err = m.encrypt(ctx, sd.info.KMSKeyID, value); err != nil {
			return nil, "", err
		}

		versionID = idgen.UUID()
	}

	var info driver.SecretInfo

	err := m.editSecret(sd, func(cur *secretData) error {
		if !cur.deletedAt.IsZero() {
			return errors.New(errors.FailedPrecondition, msgMarkedForDeletion)
		}

		now := m.opts.Clock.Now().UTC().Format(time.RFC3339)

		if description != "" {
			cur.info.Description = description
		}

		if value != nil {
			cur.versions = append(cur.versions, driver.SecretVersion{
				VersionID: versionID,
				Value:     stored,
				CreatedAt: now,
			})
			cur.promoteToCurrent(versionID)
		}

		cur.info.UpdatedAt = now
		info = cur.info

		return nil
	})
	if err != nil {
		return nil, "", err
	}

	return &info, versionID, nil
}

// TagSecret adds or overwrites tags on a secret (SecretsManager TagResource).
func (m *Mock) TagSecret(_ context.Context, name string, tags map[string]string) error {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	return m.editSecret(sd, func(cur *secretData) error {
		if cur.info.Tags == nil {
			cur.info.Tags = make(map[string]string, len(tags))
		}

		for k, v := range tags {
			cur.info.Tags[k] = v
		}

		m.touch(cur)

		return nil
	})
}

// UntagSecret removes tags by key from a secret (SecretsManager UntagResource).
func (m *Mock) UntagSecret(_ context.Context, name string, keys []string) error {
	sd, ok := m.secrets.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "secret %q not found", name)
	}

	return m.editSecret(sd, func(cur *secretData) error {
		for _, k := range keys {
			delete(cur.info.Tags, k)
		}

		m.touch(cur)

		return nil
	})
}

// touch stamps LastChangedDate. Real Secrets Manager reports it as the last
// date and time the secret "was modified in any way", so every mutation of the
// secret (tags, resource policy, rotation settings, deletion state) advances
// it.
func (m *Mock) touch(sd *secretData) {
	sd.info.UpdatedAt = m.opts.Clock.Now().UTC().Format(time.RFC3339)
}
