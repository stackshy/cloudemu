package driver

import (
	"crypto/md5" //nolint:gosec // SQS wire checksum, not a security use.
	"encoding/binary"
	"encoding/hex"
	"sort"
)

// MD5OfBody returns the hex MD5 of a message body (SQS MD5OfMessageBody).
func MD5OfBody(body string) string {
	sum := md5.Sum([]byte(body)) //nolint:gosec // wire checksum
	return hex.EncodeToString(sum[:])
}

// MD5OfMessageAttributes computes the SQS MD5OfMessageAttributes digest over the
// typed attributes, following the AWS-documented canonical encoding. Returns ""
// when there are no attributes.
func MD5OfMessageAttributes(attrs map[string]MessageAttributeValue) string {
	if len(attrs) == 0 {
		return ""
	}

	names := make([]string, 0, len(attrs))
	for k := range attrs {
		names = append(names, k)
	}

	sort.Strings(names)

	h := md5.New() //nolint:gosec // wire checksum

	for _, name := range names {
		v := attrs[name]

		writeLenPrefixed(h, []byte(name))
		writeLenPrefixed(h, []byte(v.DataType))

		if len(v.BinaryValue) > 0 && v.StringValue == "" {
			_, _ = h.Write([]byte{2})
			writeLenPrefixed(h, v.BinaryValue)
		} else {
			_, _ = h.Write([]byte{1})
			writeLenPrefixed(h, []byte(v.StringValue))
		}
	}

	return hex.EncodeToString(h.Sum(nil))
}

// writeLenPrefixed writes a 4-byte big-endian length followed by the bytes.
func writeLenPrefixed(h interface{ Write([]byte) (int, error) }, b []byte) {
	var prefix [4]byte

	binary.BigEndian.PutUint32(prefix[:], uint32(len(b))) //nolint:gosec // attribute lengths are small and non-negative
	_, _ = h.Write(prefix[:])
	_, _ = h.Write(b)
}
