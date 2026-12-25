package pagination

import (
	"encoding/base64"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// keyPrefix marks a keyed page token, so an offset token or a string the
// emulator never issued does not decode as a key.
const keyPrefix = "k:"

const badKeyToken = "the page token is not valid"

// EncodeKey turns the last key of a page into an opaque page token: an S3
// ContinuationToken, an Azure marker or a GCS pageToken. "" stays "" (no
// position).
func EncodeKey(after string) string {
	if after == "" {
		return ""
	}

	return base64.RawURLEncoding.EncodeToString([]byte(keyPrefix + after))
}

// DecodeKey returns the key a token from EncodeKey carries; "" for "".
// Anything else is InvalidArgument, which each cloud's codec maps to its
// own invalid-token error.
func DecodeKey(token string) (string, error) {
	if token == "" {
		return "", nil
	}

	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", cerrors.New(cerrors.InvalidArgument, badKeyToken)
	}

	after, ok := strings.CutPrefix(string(raw), keyPrefix)
	if !ok || after == "" {
		return "", cerrors.New(cerrors.InvalidArgument, badKeyToken)
	}

	return after, nil
}
