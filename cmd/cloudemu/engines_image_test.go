//go:build unix

package main

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeEnginesImage runs the persistence and --enforce-auth rows on the
// engines image (contrib/server/Dockerfile, CLOUDEMU_ENGINES_IMAGE) the way
// the image mode of the Real-user legs runs them on the plain image: every
// state round-trip row in the Docker modes (admin restore, crash, named
// volume), the volume restart P07, the --persist restart and restore policy
// rows, and every --enforce-auth row. The engines image runs its own
// entrypoint and flag parsing (contrib/server), so a flag it drops, such as
// --persist, loses a user's data there while the plain image keeps it.
// Binary mode skips it with servetest-skip(other-mode).
func TestServeEnginesImage(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the engines image; skipped in -short")
	}

	engines := servetest.WithImage(servetest.ImageEngines)

	t.Run("state", func(t *testing.T) { servetest.RunOn(t, servetest.ImageEngines, stateRows()) })
	t.Run("volume", func(t *testing.T) { persistDockerVolumeRestart(t, engines) })
	t.Run("persist", func(t *testing.T) { runPersistRows(t, append(persistRestartRows(), persistRestoreRows()...), engines) })
	t.Run("auth", func(t *testing.T) { runServeRows(t, enforceAuthRows(), engines) })
}
