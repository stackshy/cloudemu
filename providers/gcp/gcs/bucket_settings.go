package gcs

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.GCSBucketSettings = (*Mock)(nil)

// SetBucketDefaultHoldGCS sets defaultEventBasedHold: new objects get an
// event-based hold.
func (m *Mock) SetBucketDefaultHoldGCS(_ context.Context, bucket string, on bool) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		s.defaultEventBasedHold = on

		return nil
	})
}

const (
	extraEncryption    = "encryption"
	fieldDefaultKMSKey = "defaultKmsKeyName"
	jsonNull           = "null"
)

// kmsKeyNamePattern is the resource name of a Cloud KMS key. The project is a
// project ID, with the domain prefix older ones have, or a project number; the
// 6 character minimum of an ID is not enforced, so short local IDs work. A key
// version is not a key name.
var kmsKeyNamePattern = regexp.MustCompile(
	`^projects/(?:(?:[a-z0-9][a-z0-9.-]*:)?[a-z](?:[a-z0-9-]{0,28}[a-z0-9])?|[0-9]+)` +
		`/locations/[a-zA-Z0-9_-]{1,63}/keyRings/[a-zA-Z0-9_-]{1,63}/cryptoKeys/[a-zA-Z0-9_-]{1,63}$`)

// ValidateEncryptionGCS checks the encryption settings of a bucket request
// before any of the request is applied.
func (*Mock) ValidateEncryptionGCS(_ context.Context, encryption json.RawMessage) error {
	if len(encryption) == 0 {
		return nil
	}

	_, err := parseEncryption(encryption)

	return err
}

// SetBucketExtrasGCS merges bucket settings stored verbatim (website, logging,
// billing, ...); a JSON null removes one.
func (m *Mock) SetBucketExtrasGCS(_ context.Context, bucket string, patch map[string]json.RawMessage) error {
	return m.updateExtras(bucket, patch, false)
}

// ReplaceBucketExtrasGCS replaces the settings, clearing omitted fields.
//
//cloudemu:name SetBucketExtrasGCS
func (m *Mock) ReplaceBucketExtrasGCS(_ context.Context, bucket string, settings map[string]json.RawMessage) error {
	return m.updateExtras(bucket, settings, true)
}

func (m *Mock) updateExtras(bucket string, patch map[string]json.RawMessage, replace bool) error {
	return m.editSettings(bucket, func(s *bucketSettings) error {
		if replace || s.extras == nil {
			s.extras = make(map[string]json.RawMessage)
		}

		for k, v := range patch {
			if k == extraEncryption {
				merged, err := mergeEncryption(s.extras[k], v)
				if err != nil {
					return err
				}

				v = merged
			}

			if string(v) == jsonNull {
				delete(s.extras, k)
				continue
			}

			s.extras[k] = slices.Clone(v)
		}

		return nil
	})
}

// parseEncryption reads the encryption settings of a request, nil for a JSON
// null, and checks the default key. As elsewhere in the bucket resource, fields
// it does not define are ignored.
func parseEncryption(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sent); err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "Invalid value for encryption: %v", err)
	}

	maps.DeleteFunc(sent, func(field string, _ json.RawMessage) bool { return !isEncryptionField(field) })

	if key, ok := sent[fieldDefaultKMSKey]; ok {
		if err := validateDefaultKMSKey(key); err != nil {
			return nil, err
		}
	}

	return sent, nil
}

// isEncryptionField reports whether the bucket's encryption resource has the
// field.
func isEncryptionField(field string) bool {
	switch field {
	case fieldDefaultKMSKey, "googleManagedEncryptionEnforcementConfig",
		"customerManagedEncryptionEnforcementConfig", "customerSuppliedEncryptionEnforcementConfig":
		return true
	default:
		return false
	}
}

// validateDefaultKMSKey checks a defaultKmsKeyName value; null and the empty
// name clear the key.
func validateDefaultKMSKey(raw json.RawMessage) error {
	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for encryption.defaultKmsKeyName: %s", raw)
	}

	if name != "" && !kmsKeyNamePattern.MatchString(name) {
		return &driver.GCSBadKMSKeyError{Name: name}
	}

	return nil
}

// mergeEncryption applies an encryption patch to the bucket's current
// encryption settings. A null or empty field is removed, and the result is JSON
// null once no field is left, so the bucket reads back without encryption.
func mergeEncryption(current, patch json.RawMessage) (json.RawMessage, error) {
	sent, err := parseEncryption(patch)
	if err != nil {
		return nil, err
	}

	if sent == nil {
		return json.RawMessage(jsonNull), nil
	}

	merged := make(map[string]json.RawMessage)

	if len(current) > 0 {
		if err := json.Unmarshal(current, &merged); err != nil {
			return nil, cerrors.Newf(cerrors.Internal, "stored encryption settings are unreadable: %v", err)
		}
	}

	// An older snapshot can hold a JSON null, which empties the map.
	if merged == nil {
		merged = make(map[string]json.RawMessage)
	}

	for k, v := range sent {
		if s := string(v); s == jsonNull || s == `""` {
			delete(merged, k)
			continue
		}

		merged[k] = v
	}

	if len(merged) == 0 {
		return json.RawMessage(jsonNull), nil
	}

	return json.Marshal(merged)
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

// CheckBucketConditionGCS checks existence before the supplied conditions.
func (m *Mock) CheckBucketConditionGCS(_ context.Context, bucket string, pre driver.GCSPrecondition) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	return checkBucketCondition(bkt.settings.Load(), pre)
}

func checkBucketCondition(s *bucketSettings, pre driver.GCSPrecondition) error {
	metageneration := max(s.metageneration, 1)
	if want := pre.IfMetagenerationMatch; want != nil && metageneration != *want {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, "conditionNotMet: ifMetagenerationMatch")
	}

	if other := pre.IfMetagenerationNotMatch; other != nil && metageneration == *other {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCSReasonConditionNotMet, "conditionNotMet: ifMetagenerationNotMatch")
	}

	return nil
}
