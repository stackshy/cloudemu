package s3

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// StoredBytes returns the bytes of the objects in bucket per storage class. A
// versioned bucket pays for every version it keeps.
func (m *Mock) StoredBytes(_ context.Context, bucket string) (map[string]int64, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	out := map[string]int64{}
	versions := bkt.vers.Load().versions

	for _, chain := range versions {
		for _, v := range chain {
			if !v.deleteMarker {
				out[storageClassOrStandard(v.systemProps.StorageClass)] += v.size
			}
		}
	}

	for key, obj := range bkt.objects.All() {
		// The history of a key holds its current object too.
		if len(versions[key]) == 0 {
			out[storageClassOrStandard(obj.SystemProps.StorageClass)] += obj.Size
		}
	}

	return out, nil
}
