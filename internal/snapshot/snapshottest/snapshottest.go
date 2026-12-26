// Package snapshottest is test support for services that implement
// snapshot.Snapshottable.
package snapshottest

import (
	"context"
	"fmt"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Take snapshots s and encodes the result, with its own body
// table, ready for Restore.
func Take(ctx context.Context, s snapshot.Snapshottable, o snapshot.Options) (snapshot.Segment, error) {
	f, err := s.Snapshot(ctx, o)
	if err != nil {
		return snapshot.Segment{}, err
	}

	return snapshot.Encode(ctx, f, snapshot.BodyTable{})
}

// Provider is a cloud's provider.
type Provider interface {
	SnapshotServices() (snapshot.Services, error)
}

// Copy restores the state of every service of from, bodies included, into to.
func Copy(ctx context.Context, from, to Provider) error {
	src, err := from.SnapshotServices()
	if err != nil {
		return err
	}

	dst, err := to.SnapshotServices()
	if err != nil {
		return err
	}

	for name, s := range src {
		seg, err := Take(ctx, s, snapshot.Options{IncludeBodies: true})
		if err != nil {
			return fmt.Errorf("snapshot %s: %w", name, err)
		}

		if err := dst[name].Restore(ctx, seg); err != nil {
			return fmt.Errorf("restore %s: %w", name, err)
		}
	}

	return nil
}
