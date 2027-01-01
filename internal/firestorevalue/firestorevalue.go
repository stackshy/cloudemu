// Package firestorevalue holds the Go carriers and shared document rules for
// Firestore values that have no native Go equivalent. The wire layer stores
// them in documents and the provider's snapshot encoding preserves them.
package firestorevalue

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Reference is a referenceValue: a document resource path. A distinct type keeps
// it from round-tripping as a plain string.
type Reference string

// GeoPoint is a geoPointValue.
type GeoPoint struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// Keys an item carries next to the document's own fields: its id (the key of
// the collection's table) and its commit times. A Firestore field name never
// holds a NUL byte, so none of them can collide with a user field, not even one
// literally named "id".
const (
	KeyID         = "\x00id"
	KeyCreateTime = "\x00createTime"
	KeyUpdateTime = "\x00updateTime"
)

// MaxResourceIDBytes is the longest collection or document ID accepted by
// Firestore.
const MaxResourceIDBytes = 1500

var (
	reservedID  = regexp.MustCompile(`^__.*__$`)
	datastoreID = regexp.MustCompile(`^__id\d+__$`)
)

// ValidateID applies Firestore's collection and document ID rules.
func ValidateID(id string) error {
	switch {
	case id == "." || id == "..":
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is invalid.", id)
	case !utf8.ValidString(id):
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is not valid UTF-8.", id)
	case strings.Contains(id, "/"):
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q must not contain '/'.", id)
	case len(id) > MaxResourceIDBytes:
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id is longer than %d bytes.", MaxResourceIDBytes)
	case reservedID.MatchString(id) && !datastoreID.MatchString(id):
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is invalid because it is reserved.", id)
	}

	return nil
}

// StampTimes sets the commit times of a document about to be stored. An
// existing document keeps its create time.
func StampTimes(item, existing map[string]any, now time.Time) {
	item[KeyCreateTime] = now
	if created, ok := existing[KeyCreateTime].(time.Time); ok {
		item[KeyCreateTime] = created
	}

	item[KeyUpdateTime] = now
}
