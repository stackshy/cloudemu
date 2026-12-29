package gcs

import (
	"context"
	"encoding/json"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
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

// What a bucket reads back as when neither was set at create.
const (
	defaultBucketLocation = "US"
	defaultStorageClass   = "STANDARD"
)

// defaultContentType is the type of an object uploaded without one.
const defaultContentType = "application/octet-stream"

// GetBucketGCS implements driver.GCSExtensions.
func (m *Mock) GetBucketGCS(_ context.Context, bucket string) (*driver.BucketInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, "bucket "+bucket+" not found")
	}

	return &driver.BucketInfo{Name: bkt.Name, Region: bkt.Region, CreatedAt: bkt.CreatedAt}, nil
}

// CheckBucketConditionGCS implements driver.GCSExtensions. A missing bucket
// counts as a new one; the change that follows the check reports it.
func (m *Mock) CheckBucketConditionGCS(_ context.Context, bucket string, pre driver.GCSPrecondition) error {
	metageneration := int64(1)
	if s, err := m.settingsOf(bucket); err == nil {
		metageneration = max(s.metageneration, 1)
	}

	if want := pre.IfMetagenerationMatch; want != nil && metageneration != *want {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, "conditionNotMet: ifMetagenerationMatch")
	}

	if other := pre.IfMetagenerationNotMatch; other != nil && metageneration == *other {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, "conditionNotMet: ifMetagenerationNotMatch")
	}

	return nil
}
