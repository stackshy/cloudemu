package gcs

import (
	"crypto/sha256"
	"encoding/base64"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcsobject"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// customerKeyBytes is the length of an AES-256 key.
const customerKeyBytes = 32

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
