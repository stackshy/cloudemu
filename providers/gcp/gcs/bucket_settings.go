package gcs

import (
	"context"
	"encoding/json"
	"maps"
)

// SetBucketDefaultHoldGCS sets defaultEventBasedHold: new objects get an
// event-based hold.
func (m *Mock) SetBucketDefaultHoldGCS(_ context.Context, bucket string, on bool) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.defaultEventBasedHold = on

		return nil
	})
}

// SetBucketExtrasGCS merges bucket settings stored verbatim (website, logging,
// billing, ...); a JSON null removes one.
func (m *Mock) SetBucketExtrasGCS(_ context.Context, bucket string, patch map[string]json.RawMessage) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		if s.extras == nil {
			s.extras = make(map[string]json.RawMessage)
		}

		for k, v := range patch {
			if string(v) == "null" {
				delete(s.extras, k)
				continue
			}

			s.extras[k] = v
		}

		return nil
	})
}

// BucketSettingsGCS returns the default event-based hold and the verbatim
// bucket settings.
func (m *Mock) BucketSettingsGCS(
	_ context.Context, bucket string,
) (defaultHold bool, extras map[string]json.RawMessage, err error) {
	s, err := m.settingsOf(bucket)
	if err != nil {
		return false, nil, err
	}

	return s.defaultEventBasedHold, maps.Clone(s.extras), nil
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
	return bkt.settings.Load().defaultEventBasedHold
}
