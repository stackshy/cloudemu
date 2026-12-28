package gcs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcsobject"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// What a bucket reads back as when neither was set at create.
const (
	defaultBucketLocation = "US"
	defaultStorageClass   = "STANDARD"
)

// defaultContentType is the type of an object uploaded without one.
const defaultContentType = "application/octet-stream"

// customerKeyBytes is the length of an AES-256 key.
const customerKeyBytes = 32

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

// CustomerKeyHashGCS implements driver.GCSExtensions.
//
//cloudemu:nointercept a check of a request that makes its own driver call
func (*Mock) CustomerKeyHashGCS(key driver.GCSCustomerKey) (string, error) {
	if key == (driver.GCSCustomerKey{}) {
		return "", nil
	}

	if key.Algorithm != gcsobject.EncryptionAES256 {
		return "", keyError(driver.GCSReasonKeyAlgorithmInvalid, "Missing or invalid encryption algorithm; expected AES256.")
	}

	raw, err := base64.StdEncoding.DecodeString(key.Key)
	if err != nil || len(raw) != customerKeyBytes {
		return "", keyError(driver.GCSReasonKeyFormatInvalid, "The encryption key must be a base64-encoded 256-bit key.")
	}

	sum := sha256.Sum256(raw)
	if base64.StdEncoding.EncodeToString(sum[:]) != key.SHA256 {
		return "", keyError(driver.GCSReasonKeySHA256Invalid, "The SHA256 hash of the encryption key does not match.")
	}

	return key.SHA256, nil
}

func keyError(reason, message string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reason, message)
}
