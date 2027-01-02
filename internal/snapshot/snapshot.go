// Package snapshot defines the contract a mock implements so persist can
// capture its state and restore it under the same identities.
//
// It sits at the bottom of the import graph: it imports only the standard
// library and internal/memstore, so any mock can implement Snapshottable, and
// config can carry the writer Gate, without an import cycle back into persist.
// Discover finds a provider's services by their snapshot struct tags.
package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Options is what the destination asks of a service.
type Options struct {
	// IncludeBodies selects whether object bodies (S3 object bytes, image
	// layers) are captured. Without them an object restores as an empty one.
	IncludeBodies bool
	// Saved, when not nil, reports whether the destination holds the body
	// chunk with this digest already. A body whose chunks all do is kept also
	// without IncludeBodies: that costs nothing.
	Saved func(digest string) bool
	// Unchanged, when not nil, reports whether the destination holds this
	// generation of a service, named <provider key>/<service>, already. It is
	// not frozen then.
	Unchanged func(service string, s Versioned, generation uint64) bool
	// LoadStored reads a body out of the storage engine, for a destination
	// that takes the bytes along, such as a bundle. When it is nil the snapshot
	// says where the bytes are and needs the same engine on restore.
	LoadStored func(ctx context.Context, ref memstore.StoredRef) ([]byte, error)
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

// Versioned is a Snapshottable that can tell whether its state changed. A save
// does not encode it again while Generation returns what it did before, so a
// change that does not move it is lost: only a service whose whole state is in
// memstore stores and cells of one memstore.Counter, and in metric stores, has
// the method. A pointer type implements it.
type Versioned interface {
	Snapshottable
	// Generation returns a number that every change of the state raises.
	Generation() uint64
}

// ReferenceRebuilder restores cross-service references derived from saved
// resources. It runs after all services of the provider have loaded, before
// validation or serving. Like Restore, it must have no external side effects.
type ReferenceRebuilder interface {
	RebuildReferences(ctx context.Context) error
}

// Validator is a service that can tell whether the state it was restored with
// fits what the other services hold: a cluster and its data plane, a leased IP
// and its holder. A restore asks after every service loaded and before the new
// state serves, so an error, which names both sides, refuses the restore.
type Validator interface {
	ValidateRestored(ctx context.Context) error
}

// Segment is the encoded state of one service.
type Segment struct {
	// State has no white space between its tokens when it comes from Encode or a
	// bundle.
	State json.RawMessage
	// Bodies resolves the BodyRefs in State.
	Bodies BodySource
	// Digests names the chunks State refers to, sorted. Encode sets it.
	Digests []string
	// Stored names the bodies State leaves in the storage engine. Encode sets
	// it.
	Stored []memstore.StoredRef
}

// Decode reads State into the value v points to, as memstore.Decode does.
func (s Segment) Decode(v any) error { return memstore.Decode(s.State, v) }

// Body returns the bytes ref names. omitted is true, and the body empty, when
// the snapshot was taken without bodies: the service then restores an empty
// object, with the ETag and checksums of one.
func (s Segment) Body(ref BodyRef) (b memstore.Body, omitted bool, err error) {
	src := s.Bodies
	if src == nil {
		src = BodyTable(nil)
	}

	b, err = src.Open(ref)
	if errors.Is(err, ErrBodyOmitted) {
		return memstore.Body{}, true, nil
	}

	return b, false, err
}

// Pieces returns the pieces of an upload that Bodies.Pieces saved.
func (s Segment) Pieces(refs map[string]*BodyRef) (*memstore.Store[[]byte], error) {
	out := memstore.New[[]byte]()

	for id, ref := range refs {
		b, omitted, err := s.Body(*ref)
		if err != nil {
			return nil, fmt.Errorf("piece %s: %w", id, err)
		}

		if !omitted {
			out.Set(id, b.Bytes())
		}
	}

	return out, nil
}
