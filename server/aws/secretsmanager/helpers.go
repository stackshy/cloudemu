package secretsmanager

import (
	"encoding/base64"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// isBinary reports whether a request carried its payload as SecretBinary
// (SecretString empty, SecretBinary present).
func isBinary(secretString string, secretBinary []byte) bool {
	return secretString == "" && len(secretBinary) > 0
}

// pageWindow resolves an opaque NextToken + MaxResults into a [start,end) window
// over a stable set of length total, returning the token for the next page
// ("" on the last page). The caller sorts before paginating so the offset token
// stays valid across pages.
func pageWindow(token string, maxResults int32, total int) (start, end int, next string, err error) {
	start, err = decodePageToken(token)
	if err != nil {
		return 0, 0, "", err
	}

	if start > total {
		start = total
	}

	limit := int(maxResults)
	if limit <= 0 {
		limit = total - start
	}

	end = start + limit
	if end >= total {
		return start, total, "", nil
	}

	return start, end, encodePageToken(end), nil
}

func encodePageToken(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodePageToken(token string) (int, error) {
	if token == "" {
		return 0, nil
	}

	b, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return 0, cerrors.New(cerrors.InvalidArgument, "invalid NextToken")
	}

	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0, cerrors.New(cerrors.InvalidArgument, "invalid NextToken")
	}

	return n, nil
}
