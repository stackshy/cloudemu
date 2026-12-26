package gcs

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// StoredBytes returns the bytes of the objects in bucket per storage class,
// with the noncurrent and soft-deleted generations it still keeps.
func (m *Mock) StoredBytes(_ context.Context, bucket string) (map[string]int64, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	out := map[string]int64{}
	add := func(o *gcsObject) { out[storageClassOrStandard(o.StorageClass)] += o.Size }

	for _, o := range bkt.objects.All() {
		add(o)
	}

	for _, chain := range bkt.versions.All() {
		for _, o := range chain {
			add(o)
		}
	}

	now := m.opts.Clock.Now()

	for _, chain := range bkt.softDeleted.All() {
		for _, o := range unexpired(chain, now) {
			add(o)
		}
	}

	return out, nil
}

func storageClassOrStandard(class string) string {
	if class == "" {
		return gcsDefaultStorageClass
	}

	return class
}
