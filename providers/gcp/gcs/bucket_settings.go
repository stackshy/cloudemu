package gcs

import (
	"context"
	"encoding/json"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// SetBucketDefaultHoldGCS sets defaultEventBasedHold: new objects get an
// event-based hold.
func (m *Mock) SetBucketDefaultHoldGCS(_ context.Context, bucket string, on bool) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	bkt.defaultEventBasedHold = on

	return nil
}

// SetBucketExtrasGCS merges bucket settings stored verbatim (website, logging,
// billing, ...); a JSON null removes one.
func (m *Mock) SetBucketExtrasGCS(_ context.Context, bucket string, patch map[string]json.RawMessage) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	next := maps.Clone(bkt.extras)
	if next == nil {
		next = make(map[string]json.RawMessage)
	}

	for k, v := range patch {
		if string(v) == "null" {
			delete(next, k)
			continue
		}

		next[k] = v
	}

	bkt.extras = next

	return nil
}

// BucketSettingsGCS returns the default event-based hold and the verbatim
// bucket settings.
func (m *Mock) BucketSettingsGCS(
	_ context.Context, bucket string,
) (defaultHold bool, extras map[string]json.RawMessage, err error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return false, nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	return bkt.defaultEventBasedHold, maps.Clone(bkt.extras), nil
}

// requestedHold is the event-based hold of a new object: the one the write
// asked for, else the bucket default.
func requestedHold(bkt *bucketMeta, requested *bool) bool {
	if requested != nil {
		return *requested
	}

	return bucketDefaultHold(bkt)
}

func bucketDefaultHold(bkt *bucketMeta) bool {
	bkt.mu.Lock()
	defer bkt.mu.Unlock()

	return bkt.defaultEventBasedHold
}
