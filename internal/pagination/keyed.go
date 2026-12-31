package pagination

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strconv"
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

// Ranger is the part of memstore.Store a keyed page reads.
type Ranger[V any] interface {
	RangeFrom(after string, chunk int, fn func(key string, v V) bool)
}

// StorePage returns one page of s in key order: up to limit values whose
// keys start with prefix, after the key the token carries, skipping those
// keep rejects (a nil keep keeps all). next is the token of the next page,
// "" on the last. A limit of zero or less returns every match. A non-empty
// prefix names a parent and ends with the key separator; a key equal to it is
// not listed. The page starts at the token or the prefix and stops at the end
// of the prefix, so it costs O(log n) plus the keys it visits, and an entry
// added or removed between pages does not shift the rest. keep runs outside
// the store lock and may read other stores. The values are shared and
// read-only. A bad token is InvalidArgument.
func StorePage[V any](s Ranger[V], prefix, token string, limit int,
	keep func(key string, v V) bool,
) (items []V, next string, err error) {
	after, err := DecodeKey(token)
	if err != nil {
		return nil, "", err
	}

	after = max(after, prefix)

	var last string

	more := false
	chunk := 0

	if limit > 0 {
		chunk = limit + 1
	}

	s.RangeFrom(after, chunk, func(k string, v V) bool {
		if !strings.HasPrefix(k, prefix) {
			return false
		}

		if keep != nil && !keep(k, v) {
			return true
		}

		if limit > 0 && len(items) == limit {
			more = true

			return false
		}

		items, last = append(items, v), k

		return true
	})

	if more {
		next = EncodeKey(last)
	}

	return items, next, nil
}

// SortedPage returns one page of items in the order cmp gives their
// positions: up to limit items after the position the token carries, and the
// token of the next page, "" on the last. pos returns an item's position (its
// sort fields, unique together); cmp compares two positions. SortedPage sorts
// items in place. It is for a list whose order is not the store's key order
// (a sort field the caller picks or the API documents): the list still reads
// every item, but a page starts after the last item of the previous one, so
// an item added or removed between pages does not shift the rest. A limit of
// zero or less returns every item after the token; an empty page is nil. A
// bad token is InvalidArgument.
func SortedPage[T any](items []T, pos func(T) []string, cmp func(a, b []string) int, token string,
	limit int,
) (page []T, next string, err error) {
	after, err := decodePosition(token)
	if err != nil {
		return nil, "", err
	}

	slices.SortStableFunc(items, func(a, b T) int { return cmp(pos(a), pos(b)) })

	start := 0
	if after != nil {
		start, _ = slices.BinarySearchFunc(items, after, func(it T, p []string) int {
			if cmp(pos(it), p) <= 0 {
				return -1
			}

			return 1
		})
	}

	end := len(items)
	if limit > 0 && start+limit < end {
		end = start + limit
	}

	if start == end {
		return nil, "", nil
	}

	page = items[start:end]

	if end < len(items) {
		b, _ := json.Marshal(pos(items[end-1])) // a []string always encodes
		next = EncodeKey(string(b))
	}

	return page, next, nil
}

// defaultPageSize is the page of a request that names no size.
const defaultPageSize = 100

// ParseSize reads a requested page size, 0 when the request names none. A value
// that is not a non-negative number is refused, as AIP-158 has it.
func ParseSize(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}

	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n < 0 {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "invalid pageSize %q: must be a non-negative number", raw)
	}

	return int(n), nil
}

// Limit returns the page size for limit: 100 items when it is zero or less.
func Limit(limit int) int {
	if limit <= 0 {
		return defaultPageSize
	}

	return limit
}

// KeyedPage is SortedPage for a list handler: a limit of zero or less is the
// default page of 100 items.
func KeyedPage[T any](items []T, pos func(T) []string, cmp func(a, b []string) int, token string,
	limit int,
) (Page[T], error) {
	page, next, err := SortedPage(items, pos, cmp, token, Limit(limit))

	return Page[T]{Items: page, NextPageToken: next, HasMore: next != ""}, err
}

// decodePosition reads the position a SortedPage token carries; "" is the
// start, nil.
func decodePosition(token string) ([]string, error) {
	if token == "" {
		return nil, nil
	}

	raw, err := DecodeKey(token)
	if err != nil {
		return nil, err
	}

	var after []string
	if err := json.Unmarshal([]byte(raw), &after); err != nil || len(after) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, badKeyToken)
	}

	return after, nil
}

// Ascending compares two positions field by field.
func Ascending(a, b []string) int { return slices.Compare(a, b) }

// Descending is Ascending reversed.
func Descending(a, b []string) int { return slices.Compare(b, a) }

// IntPosition renders n as a position field that sorts as n does, negative
// numbers included: SortedPage compares positions as strings.
func IntPosition(n int64) string {
	d := strconv.FormatUint(uint64(n)^signBit, 10) //nolint:gosec // the bit pattern is the point

	return strings.Repeat("0", positionLen-len(d)) + d
}

const (
	signBit     = 1 << 63
	positionLen = 20 // digits of the largest uint64
)
