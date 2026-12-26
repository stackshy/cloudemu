package objectstorage

import "context"

// StoredBytes returns the bytes of the objects in bucket per storage tier. A
// versioned bucket pays for every version it keeps.
func (m *Mock) StoredBytes(_ context.Context, bucket string) (map[string]int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, bucketNotFound(m.namespace, bucket)
	}

	out := map[string]int64{}

	for _, chain := range bkt.versions {
		for _, v := range chain {
			if !v.deleteMarker {
				out[orDefault(v.storageTier, TierStandard)] += v.size
			}
		}
	}

	for name, obj := range bkt.objects.All() {
		// The history of a name holds its current object too.
		if len(bkt.versions[name]) == 0 {
			out[orDefault(obj.StorageTier, TierStandard)] += obj.Size
		}
	}

	return out, nil
}
