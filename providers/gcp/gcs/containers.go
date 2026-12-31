package gcs

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// Purge implements scope.Purger: it deletes the buckets with their objects, and the HMAC keys of the project.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	var gone []*bucketMeta

	_, err := m.buckets.DeleteWhere(func(_ string, b *bucketMeta) (bool, error) {
		if b.Project != in.Project {
			return false, nil
		}

		gone = append(gone, b)

		return true, nil
	})
	if err != nil {
		return err
	}

	for _, b := range gone {
		storageengine.Retire(ctx, m.opts.StorageEngine, allBodies(b)...)
	}

	_, err = m.hmacKeys.DeleteWhere(func(_ string, k *hmacKeyRecord) (bool, error) { return k.ProjectID == in.Project, nil })

	return err
}

// allBodies returns the bodies of the live, noncurrent and soft-deleted
// generations of the bucket.
func allBodies(b *bucketMeta) []memstore.Body {
	out := bodiesOf(b.objects.SortedValues())

	for _, chains := range []*memstore.Store[[]*gcsObject]{b.versions, b.softDeleted} {
		for _, chain := range chains.All() {
			out = append(out, bodiesOf(chain)...)
		}
	}

	return out
}
