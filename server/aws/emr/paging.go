package emr

import (
	"encoding/base64"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	// pageSize is how many entries EMR's list operations return per page.
	pageSize = 50
	// instancesPageSize is the documented maximum of ListInstances.
	instancesPageSize = 2000
)

// order says how a list's keys run, which decides what a marker means once its
// entry has left the list.
type order int

const (
	// listOrder is any stable order. The marker's entry must still be there.
	listOrder order = iota
	// newestFirst is descending key order. A list filtered by state can lose the
	// marker's entry between two calls; the page then starts at the next older one.
	newestFirst
)

// markerPrefix tells the markers issued here from other base64 text.
const markerPrefix = "after:"

type markerInput struct {
	Marker *string `json:"Marker"`
}

// page returns the entries after marker and the marker of the page that
// follows, "" on the last one. A marker names the last entry returned, so
// entries added in the meantime are neither repeated nor skipped.
func page[T any](items []T, marker *string, ord order, key func(T) string) (out []T, next string, err error) {
	return pageOf(items, marker, pageSize, ord, key)
}

func pageOf[T any](items []T, marker *string, size int, ord order, key func(T) string) (out []T, next string, err error) {
	start := 0

	if m := deref(marker); m != "" {
		start, err = afterMarker(items, m, ord, key)
		if err != nil {
			return nil, "", err
		}
	}

	items = items[start:]
	if len(items) <= size {
		return items, "", nil
	}

	items = items[:size]

	return items, base64.RawURLEncoding.EncodeToString([]byte(markerPrefix + key(items[size-1]))), nil
}

func afterMarker[T any](items []T, marker string, ord order, key func(T) string) (int, error) {
	invalid := cerrors.Newf(cerrors.InvalidArgument, "Marker '%s' is not valid.", marker)

	raw, err := base64.RawURLEncoding.DecodeString(marker)
	if err != nil {
		return 0, invalid
	}

	last, ok := strings.CutPrefix(string(raw), markerPrefix)
	if !ok {
		return 0, invalid
	}

	for i, item := range items {
		k := key(item)
		if k == last {
			return i + 1, nil
		}

		if ord == newestFirst && k < last {
			return i, nil
		}
	}

	if ord == newestFirst {
		return len(items), nil
	}

	return 0, invalid
}
