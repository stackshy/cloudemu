package persist

import (
	"context"
	"encoding/json"
	"fmt"
	"path"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Segments holds the encoded state of a provider's services by service name.
type Segments = map[string]json.RawMessage

// Capture is an encoded snapshot in memory. It shares the object bodies with
// the state it was taken from, because neither ever changes one, so it is
// small. Do not change one that others may use.
type Capture struct {
	Meta Meta
	// IDCounter is the shared id counter (internal/idgen), at least the suffix
	// of every id in Providers. A restore moves the counter past it, so a
	// resource created later never reuses a restored id.
	IDCounter uint64
	// Providers holds the services of each provider key, such as "gcp" or
	// "aws@us-east-1".
	Providers map[string]Segments
	// Bodies holds the object bodies of every service by digest. Two objects
	// with the same content, in one cloud or two, share one entry.
	Bodies snapshot.BodyTable
	// Stored names the object bodies that stay in the storage engine.
	Stored []memstore.StoredRef
	// Release, unless it is nil, lets the storage engine drop the bodies in
	// Stored. Whoever keeps the Capture calls it at the end.
	Release func(context.Context) `json:"-"`
}

// Capture encodes f, all of it but the object bodies. It can be called more
// than once.
func (f *Frozen) Capture(ctx context.Context) (*Capture, error) {
	c := &Capture{
		IDCounter: f.idCounter,
		Providers: make(map[string]Segments, len(f.providers)),
		Bodies:    snapshot.BodyTable{},
	}

	if f.Meta != nil {
		c.Meta = *f.Meta
	}

	for provider, services := range f.providers {
		c.Providers[provider] = make(Segments, len(services))

		for name, frozen := range services {
			seg, err := snapshot.Encode(ctx, frozen, c.Bodies)
			if err != nil {
				return nil, fmt.Errorf("encode %s: %w", path.Join(provider, name), err)
			}

			c.Providers[provider][name] = seg.State
			c.Stored = append(c.Stored, seg.Stored...)
		}
	}

	return c, nil
}

// Size returns the bytes of the encoded states and of the object bodies.
func (c *Capture) Size() int {
	size := 0

	for _, services := range c.Providers {
		for _, state := range services {
			size += len(state)
		}
	}

	for _, body := range c.Bodies {
		size += body.Len()
	}

	return size
}
