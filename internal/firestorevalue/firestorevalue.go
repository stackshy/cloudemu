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

// pathSep separates the project, database, and collection components of a
// driver table key. NUL cannot appear in any of them, so it cannot collide
// with real path content.
const pathSep = "\x00"

// ProjectPrefix is the prefix shared by every database and collection key of a
// project.
func ProjectPrefix(project string) string { return project + pathSep }

// DatabaseKey identifies a project's database in provider metadata.
func DatabaseKey(project, database string) string {
	return project + pathSep + database
}

// NamespacePrefix is the prefix scoping collections to one project database.
func NamespacePrefix(project, database string) string {
	return project + pathSep + database + pathSep
}

// CollectionKey is the namespaced driver table key of a Firestore collection.
func CollectionKey(project, database, collection string) string {
	return NamespacePrefix(project, database) + collection
}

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
		return cerrors.Newf(cerrors.InvalidArgument, "Resource id %q is invalid because it contains a forward slash (/).", id)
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

// SplitFieldPath splits a field path on its unquoted '.' separators. A segment
// wrapped in backticks may contain any character, with a backtick or backslash
// escaped by a backslash; the quoting is stripped.
func SplitFieldPath(path string) []string {
	var (
		segs    []string
		b       strings.Builder
		inTick  bool
		escaped bool
	)

	for _, r := range path {
		switch {
		case escaped:
			b.WriteRune(r)

			escaped = false
		case r == '\\' && inTick:
			escaped = true
		case r == '`':
			inTick = !inTick
		case r == '.' && !inTick:
			segs = append(segs, b.String())
			b.Reset()
		default:
			b.WriteRune(r)
		}
	}

	return append(segs, b.String())
}
