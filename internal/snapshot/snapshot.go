// Package snapshot defines the contract a mock implements so persist can
// capture its state and restore it under the same identities.
//
// It sits at the bottom of the import graph: it imports only the standard
// library, so any mock can implement Snapshottable, and config can carry the
// writer Gate, without an import cycle back into persist. Discover finds a
// provider's services by their snapshot struct tags.
package snapshot

import (
	"context"
	"encoding/json"
)

// Options is what the destination asks of a service.
type Options struct {
	// IncludeBodies selects whether large object bodies (e.g. S3 object bytes)
	// are captured; false yields a metadata-only snapshot.
	IncludeBodies bool
}

// Snapshottable is implemented by every service that owns durable state.
// Resource IDs and cross-reference keys are kept as they are, so a round trip
// is transparent to clients, unlike a driver-level replay that mints new IDs.
type Snapshottable interface {
	// Snapshot returns a view of the whole state that later writes cannot
	// change.
	Snapshot(ctx context.Context, o Options) (Frozen, error)
	// Restore loads seg into a freshly built service. It must not call an
	// engine, make a network call, start a goroutine or call another service.
	Restore(ctx context.Context, seg Segment) error
}

// Segment is the encoded state of one service.
type Segment struct {
	State json.RawMessage
}
