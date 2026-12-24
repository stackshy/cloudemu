package gcs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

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
