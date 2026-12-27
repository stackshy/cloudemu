// Package snapshottest is test support for services that implement
// snapshot.Snapshottable.
package snapshottest

import (
	"bytes"
	"context"
	"errors"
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

var (
	errChanged   = errors.New("a write changed a state that was frozen before it")
	errUnchanged = errors.New("write changed nothing in the state")
	errNoBodies  = errors.New("the state holds no bodies")
	errDropped   = errors.New("a snapshot without bodies dropped the ones that are saved")
	errKept      = errors.New("a snapshot without bodies refers to one that is not saved")
)

// KeepsSaved fails unless a snapshot of s without bodies still refers to the
// ones its destination holds already, and to no other. s must hold a body.
func KeepsSaved(ctx context.Context, s snapshot.Snapshottable) error {
	f, err := s.Snapshot(ctx, snapshot.Options{IncludeBodies: true})
	if err != nil {
		return err
	}

	table := snapshot.BodyTable{}

	full, err := snapshot.Encode(ctx, f, table)
	if err != nil {
		return err
	}

	if len(table) == 0 {
		return errNoBodies
	}

	kept, err := Take(ctx, s, snapshot.Options{Saved: func(digest string) bool { return table[digest] != nil }})
	if err != nil {
		return err
	}

	if !bytes.Equal(kept.State, full.State) {
		return fmt.Errorf("%w:\n%s\nwant\n%s", errDropped, kept.State, full.State)
	}

	none, err := Take(ctx, s, snapshot.Options{Saved: func(string) bool { return false }})
	if err == nil && len(none.Digests) != 0 {
		return fmt.Errorf("%w: %s", errKept, none.State)
	}

	return err
}

// Isolated freezes the state of s, runs write while it encodes that, and fails
// unless every encoding is the state from before write. write should edit what
// s holds, not only add to it.
func Isolated(ctx context.Context, s snapshot.Snapshottable, write func() error) error {
	frozen, err := s.Snapshot(ctx, snapshot.Options{IncludeBodies: true})
	if err != nil {
		return err
	}

	// Another freeze from the same moment tells what the state was.
	before, err := Take(ctx, s, snapshot.Options{IncludeBodies: true})
	if err != nil {
		return err
	}

	written := make(chan error, 1)

	go func() { written <- write() }()

	for done := false; !done; {
		select {
		case writeErr := <-written:
			if writeErr != nil {
				return fmt.Errorf("write: %w", writeErr)
			}

			done = true
		default:
		}

		seg, encodeErr := snapshot.Encode(ctx, frozen, snapshot.BodyTable{})
		if encodeErr != nil {
			return encodeErr
		}

		if !bytes.Equal(seg.State, before.State) {
			return fmt.Errorf("%w:\n%s\nwant\n%s", errChanged, seg.State, before.State)
		}
	}

	after, err := Take(ctx, s, snapshot.Options{IncludeBodies: true})
	if err == nil && bytes.Equal(after.State, before.State) {
		return errUnchanged
	}

	return err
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
