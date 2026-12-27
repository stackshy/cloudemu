// Package firestorevalue holds the Go carriers for the Firestore value types
// that have no native Go equivalent, and the order Firestore gives values. The
// wire layer stores the carriers in documents and the provider's snapshot
// encoding preserves them.
package firestorevalue

// Reference is a referenceValue: a document resource path. A distinct type keeps
// it from round-tripping as a plain string.
type Reference string

// GeoPoint is a geoPointValue.
type GeoPoint struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}
