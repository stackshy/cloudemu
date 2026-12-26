package blobstorage

import (
	"context"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// StoredBytes returns the bytes of the blobs in a storage account, or in a
// container of the default account, per access tier. Previous versions and
// soft-deleted blobs count. Snapshots do not: Azure bills only the blocks that
// changed since, which are not tracked.
func (m *Mock) StoredBytes(ctx context.Context, bucket string) (map[string]int64, error) {
	attrs, err := m.BucketAttributes(ctx, bucket)
	if err != nil {
		return nil, err
	}

	var containers []*containerMeta

	// The default namespace may hold a container of an account's name.
	if ctr, ok := m.containers.Get(bucket); ok {
		containers = append(containers, ctr)
	}

	if m.accounts.Has(bucket) && !isDefaultAccount(bucket) {
		for _, key := range m.accountContainerKeys(bucket) {
			if ctr, ok := m.containers.Get(key); ok {
				containers = append(containers, ctr)
			}
		}
	} else if len(containers) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "container %q not found", bucket)
	}

	out := map[string]int64{}

	for _, ctr := range containers {
		for _, blob := range m.billedBlobs(ctr) {
			tier := blob.AccessTier
			if tier == "" {
				tier = attrs.AccessTier
			}

			out[tier] += blob.Size
		}
	}

	return out, nil
}

// billedBlobs returns the live blobs of ctr, their previous versions and the
// soft-deleted blobs still inside their retention window.
func (m *Mock) billedBlobs(ctr *containerMeta) []*blobObject {
	live := ctr.objects.All()
	out := make([]*blobObject, 0, len(live))

	for blob := range maps.Values(live) {
		out = append(out, blob)
	}

	for _, v := range ctr.versions.All() {
		// The current version is the live blob itself.
		if cur, ok := live[v.Key]; !ok || cur.VersionID != v.VersionID {
			out = append(out, v)
		}
	}

	now := m.opts.Clock.Now().UTC()

	for _, blob := range ctr.softDeleted.All() {
		if _, expired := remainingRetentionDays(blob, now); !expired {
			out = append(out, blob)
		}
	}

	return out
}
