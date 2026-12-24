package gcs

import (
	"maps"
	"net/http"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// maxBucketLabels is the most labels one bucket accepts.
const maxBucketLabels = 64

// The label rules of https://cloud.google.com/storage/docs/tags-and-labels:
// at most 63 lowercase or international letters, digits, underscores and
// dashes; a key is not empty and starts with a letter.
var (
	labelKeyPattern   = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValuePattern = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)
)

// validateLabels checks a bucket's complete label set.
func validateLabels(labels map[string]string) error {
	if len(labels) > maxBucketLabels {
		return cerrors.Newf(cerrors.InvalidArgument,
			"A bucket can have at most %d labels, got %d.", maxBucketLabels, len(labels))
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if !labelKeyPattern.MatchString(k) {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid label key %q: a key must start with a lowercase letter "+
				"and contain at most 63 lowercase letters, digits, underscores or dashes.", k)
		}

		if v := labels[k]; !labelValuePattern.MatchString(v) {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid value %q for label %q: a value can contain "+
				"at most 63 lowercase letters, digits, underscores or dashes.", v, k)
		}
	}

	return nil
}

// validateStorageClass checks the storage class a write asks for; empty selects
// the bucket's default. The names are those of
// https://cloud.google.com/storage/docs/storage-classes, legacy ones included.
func validateStorageClass(class string) error {
	switch class {
	case "", gcsDefaultStorageClass, "NEARLINE", "COLDLINE", "ARCHIVE", "RAPID",
		"MULTI_REGIONAL", "REGIONAL", "DURABLE_REDUCED_AVAILABILITY":
		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid storage class: '%s'", class)
	}
}

// verifyChecksums rejects an upload whose declared MD5 or CRC32C does not match
// the received bytes.
func verifyChecksums(data []byte, wantMD5, wantCRC32C string) error {
	if wantMD5 == "" && wantCRC32C == "" {
		return nil
	}

	gotMD5, gotCRC := checksums(data)

	if wantMD5 != "" && wantMD5 != gotMD5 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Provided MD5 hash %q doesn't match calculated MD5 hash %q.", wantMD5, gotMD5)
	}

	if wantCRC32C != "" && wantCRC32C != gotCRC {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Provided CRC32C %q doesn't match calculated CRC32C %q.", wantCRC32C, gotCRC)
	}

	return nil
}

// VerifyCustomerKeyGCS checks the key hash supplied to read an object's data
// against the one the object was written with.
func (*Mock) VerifyCustomerKeyGCS(objectSHA256, suppliedSHA256 string) error {
	var reason, message string

	switch {
	case objectSHA256 == suppliedSHA256:
		return nil
	case suppliedSHA256 == "":
		reason = "resourceIsEncryptedWithCustomerEncryptionKey"
		message = "The target object is encrypted by a customer-supplied encryption key."
	case objectSHA256 == "":
		reason = "resourceNotEncryptedWithCustomerEncryptionKey"
		message = "The target object is not encrypted by a customer-supplied encryption key."
	default:
		reason = "customerEncryptionKeyIsIncorrect"
		message = "The provided encryption key is incorrect."
	}

	return &driver.GCSAPIError{
		Status: http.StatusBadRequest, Reason: reason, Message: message,
		Cause: cerrors.New(cerrors.InvalidArgument, message),
	}
}
