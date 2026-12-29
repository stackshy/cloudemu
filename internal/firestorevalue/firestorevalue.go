// Package firestorevalue holds the Go carriers for the Firestore value types
// that have no native Go equivalent. The wire layer stores them in documents and
// the provider's snapshot encoding preserves them.
package firestorevalue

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
