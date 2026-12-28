package gcs

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcsobject"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	encryptionHeaderPrefix = "X-Goog-Encryption-"
	customerKeyBytes       = 32
)

// parseCustomerKey validates the customer-supplied encryption headers with the
// given prefix and returns the key's SHA-256, or "" when none were sent. The
// key itself is never stored.
func parseCustomerKey(h http.Header, prefix string) (string, error) {
	algorithm := h.Get(prefix + "Algorithm")
	key := h.Get(prefix + "Key")
	digest := h.Get(prefix + "Key-Sha256")

	if algorithm == "" && key == "" && digest == "" {
		return "", nil
	}

	if algorithm != gcsobject.EncryptionAES256 {
		return "", keyError(storagedriver.GCSReasonKeyAlgorithmInvalid, "Missing or invalid encryption algorithm; expected AES256.")
	}

	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != customerKeyBytes {
		return "", keyError(storagedriver.GCSReasonKeyFormatInvalid, "The encryption key must be a base64-encoded 256-bit key.")
	}

	sum := sha256.Sum256(raw)
	if base64.StdEncoding.EncodeToString(sum[:]) != digest {
		return "", keyError(storagedriver.GCSReasonKeySHA256Invalid, "The SHA256 hash of the encryption key does not match.")
	}

	return digest, nil
}

func keyError(reason, message string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reason, message)
}

// customerKeySHA returns the valid key hash a read request carries, else "".
// A malformed key reads as a wrong one.
func customerKeySHA(r *http.Request) string {
	digest, err := parseCustomerKey(r.Header, encryptionHeaderPrefix)
	if err != nil {
		return "invalid"
	}

	return digest
}

// withCustomerKey records the request's encryption key hash on attrs.
func withCustomerKey(r *http.Request, attrs *storagedriver.GCSObjectAttrs) error {
	digest, err := parseCustomerKey(r.Header, encryptionHeaderPrefix)
	attrs.CustomerKeySHA256 = digest

	return err
}

func (h *Handler) verifyKey(objectSHA, supplied string) error {
	if h.keys == nil {
		return nil
	}

	return h.keys.VerifyCustomerKeyGCS(objectSHA, supplied)
}

// hideHashesWithoutKey drops the digests of a customer-encrypted object unless
// the request carries its key; a wrong key is an error.
func (h *Handler) hideHashesWithoutKey(r *http.Request, info *storagedriver.ObjectInfo) error {
	if info.CustomerKeySHA256 == "" {
		return nil
	}

	if key := customerKeySHA(r); key != "" {
		return h.verifyKey(info.CustomerKeySHA256, key)
	}

	info.MD5, info.CRC32C = "", ""

	return nil
}

// showHashes restores the digests of a customer-encrypted object for a request
// that proved it holds the key.
func showHashes(res *objectResource, info *storagedriver.ObjectInfo) {
	res.MD5Hash, res.CRC32C = info.MD5, info.CRC32C
}

// withDeclaredHashes adds the digests of an X-Goog-Hash header
// ("crc32c=...,md5=...") that the metadata did not already declare.
func withDeclaredHashes(r *http.Request, attrs *storagedriver.GCSObjectAttrs) {
	for _, header := range r.Header.Values("X-Goog-Hash") {
		for _, part := range strings.Split(header, ",") {
			name, value, _ := strings.Cut(strings.TrimSpace(part), "=")

			switch {
			case name == "crc32c" && attrs.ExpectedCRC32C == "":
				attrs.ExpectedCRC32C = value
			case name == "md5" && attrs.ExpectedMD5 == "":
				attrs.ExpectedMD5 = value
			}
		}
	}
}
