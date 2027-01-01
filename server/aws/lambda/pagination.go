package lambda

import (
	"encoding/base64"
	"net/url"
	"strconv"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
)

// defaultMaxItems is the page size Lambda applies when ListFunctions omits
// MaxItems. Real Lambda defaults to 50.
const defaultMaxItems = 50

// pageWindow computes the [start, end) slice bounds for a ListFunctions request
// given its Marker/MaxItems parameters and the total number of (already sorted)
// items. It returns the next Marker and whether the result is truncated. The
// Marker is an opaque base64-encoded offset into the sorted list, stable as long
// as the caller sorts deterministically.
func pageWindow(total int, form url.Values) (start, end int, nextMarker string, truncated bool) {
	start = decodeMarker(form.Get("Marker"))
	if start > total {
		start = total
	}

	maxItems := defaultMaxItems

	if v := form.Get("MaxItems"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			maxItems = n
		}
	}

	end = pagination.End(start, maxItems, total)
	if end >= total {
		return start, total, "", false
	}

	return start, end, encodeMarker(end), true
}

// decodeMarker parses an opaque Marker back into an offset. A missing or
// malformed marker resets to the start of the list.
func decodeMarker(marker string) int {
	if marker == "" {
		return 0
	}

	raw, err := base64.StdEncoding.DecodeString(marker)
	if err != nil {
		return 0
	}

	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// encodeMarker turns an offset into an opaque Marker string.
func encodeMarker(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}
