// Package persisttest is test support: it moves provider state through real
// bundles.
package persisttest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
)

// provider is the key Save and Load use for their one provider.
const provider = "provider"

var (
	errReplayOnly = errors.New("persisttest: a replayed segment cannot be restored into")
	errState      = errors.New("persisttest: bad state directory")
)

// Capture freezes targets and encodes them.
func Capture(ctx context.Context, targets map[string]persist.Services, o persist.Options) (*persist.Capture, error) {
	f, err := persist.Freeze(ctx, targets, o, nil, 0)
	if err != nil {
		return nil, err
	}

	return f.Capture(ctx)
}

// Export returns the state of targets as a bundle.
func Export(ctx context.Context, targets map[string]persist.Services, o persist.Options) ([]byte, error) {
	f, err := persist.Freeze(ctx, targets, o, nil, 0)
	if err != nil {
		return nil, err
	}

	return write(ctx, f)
}

// Restore loads a bundle into targets.
func Restore(ctx context.Context, bundle []byte, targets map[string]persist.Services) error {
	_, err := persist.RestoreBundle(ctx, bytes.NewReader(bundle), targets, nil)

	return err
}

// Save is Export for the services of one provider.
func Save(ctx context.Context, services persist.Services, o persist.Options) ([]byte, error) {
	return Export(ctx, map[string]persist.Services{provider: services}, o)
}

// Load restores a bundle of Save into the services of a new provider.
func Load(ctx context.Context, services persist.Services, bundle []byte) error {
	return Restore(ctx, bundle, map[string]persist.Services{provider: services})
}

// Bundle writes c as a bundle, for a test that edits a snapshot.
func Bundle(ctx context.Context, c *persist.Capture) ([]byte, error) {
	f, err := frozen(ctx, c)
	if err != nil {
		return nil, err
	}

	if c.Meta.Name != "" || c.Meta.CreatedAt != "" {
		f.Meta = &c.Meta
	}

	return write(ctx, f)
}

// frozen returns c as if it was just taken from the services of a server.
func frozen(ctx context.Context, c *persist.Capture) (*persist.Frozen, error) {
	idgen.AdvanceTo(c.IDCounter)

	targets := make(map[string]persist.Services, len(c.Providers))
	for key, states := range c.Providers {
		targets[key] = persist.Services{}
		for name, state := range states {
			targets[key][name] = replay{state: state, bodies: c.Bodies}
		}
	}

	return persist.Freeze(ctx, targets, persist.Options{IncludeBodies: true}, nil, 0)
}

func write(ctx context.Context, f *persist.Frozen) ([]byte, error) {
	var out bytes.Buffer
	if err := f.WriteBundle(ctx, &out); err != nil {
		return nil, err
	}

	return out.Bytes(), nil
}

// replay is a service whose state is a segment of a Capture.
type replay struct {
	state  json.RawMessage
	bodies snapshot.BodyTable
}

func (r replay) Snapshot(context.Context, snapshot.Options) (snapshot.Frozen, error) { return r, nil }

func (replay) Restore(context.Context, snapshot.Segment) error { return errReplayOnly }

func (r replay) Encode(_ context.Context, e *snapshot.Encoder) error {
	for digest, chunk := range r.bodies {
		if bytes.Contains(r.state, []byte(digest)) {
			e.Body(memstore.BodyFromChunks([]*memstore.Chunk{chunk}))
		}
	}

	return e.State(r.state)
}
