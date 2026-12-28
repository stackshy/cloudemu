package gcs

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Purge implements scope.Purger: it deletes the buckets with their objects, and the HMAC keys of the project.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	_, err := m.buckets.DeleteWhere(func(_ string, b *bucketMeta) (bool, error) { return b.Project == in.Project, nil })
	if err != nil {
		return err
	}

	_, err = m.hmacKeys.DeleteWhere(func(_ string, k *hmacKeyRecord) (bool, error) { return k.ProjectID == in.Project, nil })

	return err
}
