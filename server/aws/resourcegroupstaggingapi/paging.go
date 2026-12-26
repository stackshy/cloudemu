package resourcegroupstaggingapi

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Bounds AWS puts on ResourcesPerPage, and the page size when it is left out.
const (
	minResourcesPerPage     = 1
	maxResourcesPerPage     = 100
	defaultResourcesPerPage = 50
)

// resourcesPerPage returns the page size of a GetResources request, writing the
// error and returning false when the caller asked for one out of range.
func resourcesPerPage(w http.ResponseWriter, requested *int) (int, bool) {
	if requested == nil {
		return defaultResourcesPerPage, true
	}

	if n := *requested; n < minResourcesPerPage || n > maxResourcesPerPage {
		wire.WriteJSONError(w, http.StatusBadRequest, "InvalidParameterException",
			fmt.Sprintf("ResourcesPerPage %d is outside %d-%d", n, minResourcesPerPage, maxResourcesPerPage))

		return 0, false
	}

	return *requested, true
}

// page resolves the [from,to) window and the next PaginationToken for a slice of
// the given length, resuming from token and chunking in size-element pages. next
// is "" when no further page remains. A token this service did not hand out is an
// error, and page writes it and returns false.
func page(w http.ResponseWriter, total int, token string, size int) (from, to int, next string, ok bool) {
	start, ok := decodeOffsetToken(token)
	if !ok {
		wire.WriteJSONError(w, http.StatusBadRequest, "PaginationTokenExpiredException",
			"The specified PaginationToken is not valid or has expired")

		return 0, 0, "", false
	}

	if start > total {
		start = total
	}

	if size >= total-start {
		return start, total, "", true
	}

	return start, start + size, encodeOffsetToken(start + size), true
}

// decodeOffsetToken parses a PaginationToken produced by encodeOffsetToken back
// into a slice offset. An empty token is the first page; ok is false for a token
// that encodeOffsetToken cannot have produced.
func decodeOffsetToken(tok string) (offset int, ok bool) {
	if tok == "" {
		return 0, true
	}

	raw, err := base64.StdEncoding.DecodeString(tok)
	if err != nil {
		return 0, false
	}

	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 0 {
		return 0, false
	}

	return n, true
}

// encodeOffsetToken renders a slice offset as an opaque PaginationToken.
func encodeOffsetToken(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}
