package gcs

import (
	"net/http"
	"strings"

	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const encryptionHeaderPrefix = "X-Goog-Encryption-"

// parseCustomerKey reads the customer-supplied encryption headers with the
// given prefix and returns the key's SHA-256, or "" when none were sent.
func (h *Handler) parseCustomerKey(headers http.Header, prefix string) (string, error) {
	return h.ext.CustomerKeyHashGCS(storagedriver.GCSCustomerKey{
		Algorithm: headers.Get(prefix + "Algorithm"), Key: headers.Get(prefix + "Key"), SHA256: headers.Get(prefix + "Key-Sha256"),
	})
}

// customerKeySHA returns the valid key hash a read request carries, else "".
// A malformed key reads as a wrong one.
func (h *Handler) customerKeySHA(r *http.Request) string {
	digest, err := h.parseCustomerKey(r.Header, encryptionHeaderPrefix)
	if err != nil {
		return "invalid"
	}

	return digest
}

// withCustomerKey records the request's encryption key hash on attrs.
func (h *Handler) withCustomerKey(r *http.Request, attrs *storagedriver.GCSObjectAttrs) error {
	digest, err := h.parseCustomerKey(r.Header, encryptionHeaderPrefix)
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

	if key := h.customerKeySHA(r); key != "" {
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
