package elasticache

import (
	"context"
	"encoding/base64"
	"net/http"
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

// pageParams names a list call's paging parameters and their limits.
type pageParams struct {
	maxKey, markerKey string
	lo, hi            int
}

// recordPaging pages the MaxRecords/Marker list calls; resultsPaging the
// MaxResults/NextToken ones.
func recordPaging() pageParams {
	return pageParams{maxKey: "MaxRecords", markerKey: "Marker", lo: 1, hi: maxListRecords}
}

func resultsPaging() pageParams {
	return pageParams{maxKey: "MaxResults", markerKey: "NextToken", lo: 1, hi: maxServerlessResults}
}

// writeDescribeList runs a describe call, pages its items, renders each through
// conv and writes <action>Result built by build from the page and next marker.
func writeDescribeList[T, X any](
	w http.ResponseWriter, r *http.Request, action string, pp pageParams,
	fetch func() ([]T, error), conv func(*T) X, build func(page []X, next string) any,
) {
	items, err := fetch()
	if err != nil {
		writeErr(w, err)
		return
	}

	page, next, err := pageWith(r.Form, pp.maxKey, pp.markerKey, pp.lo, pp.hi, items)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]X, 0, len(page))
	for i := range page {
		out = append(out, conv(&page[i]))
	}

	writeResult(w, action, build(out, next))
}

// writeDescribeByID is writeDescribeList for a describe call keyed by one
// optional id parameter.
func writeDescribeByID[T, X any](
	w http.ResponseWriter, r *http.Request, action, idKey string,
	fetch func(ctx context.Context, id string) ([]T, error), conv func(*T) X, pp pageParams, build func(page []X, next string) any,
) {
	writeDescribeList(w, r, action, pp,
		func() ([]T, error) { return fetch(r.Context(), r.Form.Get(idKey)) }, conv, build)
}
