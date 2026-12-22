package elasticache

import (
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	ecprovider "github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
)

// Describe* list calls take MaxRecords (20-100, default 100) and an opaque
// Marker returned when more records remain.
const (
	minListRecords     = 20
	maxListRecords     = 100
	markerPrefix       = "ec-off:"
	faultInvalidParamV = ecprovider.FaultInvalidParameterValue
)

func paramValueError(format string, args ...any) error {
	return ecprovider.NewFault(cerrors.InvalidArgument, faultInvalidParamV, format, args...)
}

// pageOf applies MaxRecords/Marker to a fully materialized list and returns the
// page with the marker for the next one ("" at the end).
func pageOf[T any](form url.Values, items []T) (page []T, next string, err error) {
	return pageWith(form, "MaxRecords", "Marker", minListRecords, maxListRecords, items)
}

// pageWith is pageOf with the parameter names and limits supplied, for the
// MaxResults/NextToken style of the serverless and RBAC calls.
func pageWith[T any](form url.Values, maxKey, markerKey string, lo, hi int, items []T) (page []T, next string, err error) {
	limit := hi

	if raw := form.Get(maxKey); raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil || n < lo || n > hi {
			return nil, "", paramValueError("%s must be between %d and %d", maxKey, lo, hi)
		}

		limit = n
	}

	start := 0

	if mk := form.Get(markerKey); mk != "" {
		start, err = decodeMarker(mk)
		if err != nil || start > len(items) {
			return nil, "", paramValueError("Invalid %s: %s", markerKey, mk)
		}
	}

	end := min(start+limit, len(items))
	if end < len(items) {
		next = base64.RawURLEncoding.EncodeToString([]byte(markerPrefix + strconv.Itoa(end)))
	}

	return items[start:end], next, nil
}

func decodeMarker(marker string) (int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(marker)
	if err != nil {
		return 0, err
	}

	rest, ok := strings.CutPrefix(string(raw), markerPrefix)
	if !ok {
		return 0, cerrors.New(cerrors.InvalidArgument, "bad marker")
	}

	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return 0, cerrors.New(cerrors.InvalidArgument, "bad marker")
	}

	return n, nil
}
