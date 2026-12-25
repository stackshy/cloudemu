// Package snapshottest is test support for services that implement
// snapshot.Snapshottable.
package snapshottest

import (
	"context"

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
