package serverkit

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/stackshy/cloudemu/v2/persist"
)

// fillFromStateFile loads the state file into set, the first provider set. A
// missing or empty file is not an error: the server just starts empty, exactly
// as it does without --persist. Any other error stops the start and leaves the
// file alone, because starting empty would save over the user's state at the
// next save. Sections of providers that do not run are skipped.
func (a *App) fillFromStateFile(ctx context.Context, set *providerSet) error {
	path := a.cfg.StateFile

	snap, err := persist.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || emptyFile(path) {
			return nil // first run, nothing to restore
		}

		return fmt.Errorf("restore persisted state: %w: move or delete it to start empty", err)
	}

	a.dropStopped(&snap)

	if err := set.restoreInto(ctx, &snap); err != nil {
		return fmt.Errorf("restore persisted state: state file %s: %w; the file was not changed: move or delete it to start empty",
			path, err)
	}

	return nil
}

// emptyFile reports whether path is a regular file of zero bytes.
func emptyFile(path string) bool {
	fi, err := os.Stat(path)

	return err == nil && fi.Mode().IsRegular() && fi.Size() == 0
}
