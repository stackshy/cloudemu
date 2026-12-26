package serverkit

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/stackshy/cloudemu/v2/persist"
)

// restoreState loads the snapshot at path (if any) into the freshly-built
// providers, the Kubernetes data plane among them. A missing or empty file is
// not an error: the server just starts empty, exactly as it does without
// --persist. Any other read error stops the start and leaves the file alone,
// because starting empty would save over the user's state at the next save.
// Providers present in the snapshot but not running now are skipped.
func restoreState(
	ctx context.Context, path string, targets map[string]persist.Services,
	ensure func(providerKey string) (persist.Services, bool, error),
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
	return persist.RestoreAllWithFactory(ctx, &snap, targets, ensure)
}

// emptyFile reports whether path is a regular file of zero bytes.
func emptyFile(path string) bool {
	fi, err := os.Stat(path)

	return err == nil && fi.Mode().IsRegular() && fi.Size() == 0
}

// snapshotState exports the state of every target and writes the snapshot
// file. Called on a background tick / after Shutdown, so the providers are
// quiescent.
func snapshotState(ctx context.Context, path string, includeAssets bool, targets map[string]persist.Services) error {
	snap, err := persist.ExportAll(ctx, targets, persist.Options{IncludeAssets: includeAssets})
	if err != nil {
		return err
	}

	return snap.WriteFile(path)
}
