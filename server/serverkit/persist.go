package serverkit

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// restoreState loads the snapshot at path (if any) into the freshly-built
// providers and the shared Kubernetes data plane. A missing or empty file is
// not an error: the server just starts empty, exactly as it does without
// --persist. Any other read error stops the start and leaves the file alone,
// because starting empty would save over the user's state at the next save.
// Providers present in the snapshot but not running now are skipped. k8s may
// be nil (the data plane is disabled), in which case any persisted Kubernetes
// state is left alone.
func restoreState(
	ctx context.Context, path string, targets map[string]persist.Services,
	ensure func(providerKey string) (persist.Services, bool, error), k8s *kubernetes.APIServer,
) error {
	snap, err := persist.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || emptyFile(path) {
			return nil // first run, nothing to restore
		}

		return fmt.Errorf("%w: move or delete it to start empty", err)
	}

	// ensure materializes an AWS region ("aws@<region>") captured in the snapshot
	// but not live yet, so a stop→start brings back every region, not just the
	// default one.
	if err := persist.RestoreAllWithFactory(ctx, &snap, targets, ensure); err != nil {
		return err
	}

	return restoreKubernetes(ctx, &snap, k8s)
}

// emptyFile reports whether path is a regular file of zero bytes.
func emptyFile(path string) bool {
	fi, err := os.Stat(path)

	return err == nil && fi.Mode().IsRegular() && fi.Size() == 0
}

// restoreKubernetes reinstates the shared Kubernetes data plane from the
// top-level Kubernetes field. It is a no-op when the data plane is disabled or
// the snapshot carries no Kubernetes state, and fails loudly otherwise so a
// broken data-plane snapshot surfaces rather than silently leaving restored
// kubeconfigs pointing at empty clusters.
func restoreKubernetes(ctx context.Context, snap *persist.Snapshot, k8s *kubernetes.APIServer) error {
	if k8s == nil || len(snap.Kubernetes) == 0 {
		return nil
	}

	if err := k8s.Restore(ctx, snapshot.Segment{State: snap.Kubernetes}); err != nil {
		return fmt.Errorf("restore kubernetes data plane: %w", err)
	}

	return nil
}

// exportSnapshot captures every running provider's state and, when a data plane
// is wired, attaches the shared Kubernetes state. It is the single place the
// providers-before-Kubernetes ordering is enforced, shared by the flusher save
// and the admin snapshot endpoint so the two export call sites can never drift.
//
// The ordering is a correctness requirement, not a preference: a CreateCluster
// completing between the two captures inserts a provider-side UID whose
// ClusterState a later Kubernetes capture would still see, but never the reverse.
// Capturing providers first bounds the race to the harmless direction (an
// orphan ClusterState with no provider reference), never a dangling provider UID
// that restores to a 404.
func exportSnapshot(
	ctx context.Context, targets map[string]persist.Services, k8s *kubernetes.APIServer, includeAssets bool,
) (persist.Snapshot, error) {
	snap, err := persist.ExportAll(ctx, targets, persist.Options{IncludeAssets: includeAssets})
	if err != nil {
		return persist.Snapshot{}, err
	}

	if k8s != nil {
		f, err := k8s.Snapshot(ctx, snapshot.Options{IncludeBodies: includeAssets})
		if err != nil {
			return persist.Snapshot{}, fmt.Errorf("snapshot kubernetes data plane: %w", err)
		}

		seg, err := snapshot.Encode(ctx, f, snap.Bodies)
		if err != nil {
			return persist.Snapshot{}, fmt.Errorf("encode kubernetes data plane: %w", err)
		}

		snap.Kubernetes = seg.State
	}

	return snap, nil
}

// snapshotState exports every running provider's state plus the shared Kubernetes
// data plane and writes the snapshot file. Called on a background tick / after
// Shutdown, so the providers are quiescent.
func snapshotState(
	ctx context.Context, path string, includeAssets bool,
	targets map[string]persist.Services, k8s *kubernetes.APIServer,
) error {
	snap, err := exportSnapshot(ctx, targets, k8s, includeAssets)
	if err != nil {
		return err
	}

	return snap.WriteFile(path)
}
