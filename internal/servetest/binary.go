//go:build unix

package servetest

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// built is the cloudemu binary this test process builds once when
// CLOUDEMU_BIN is not set.
//
//nolint:gochecknoglobals // one build per test process, shared by every test in it
var built struct {
	once sync.Once
	path string
	err  error
}

const binDirPrefix = "cloudemu-servetest-bin-"

// binary returns the cloudemu binary: CLOUDEMU_BIN, or a build of
// ./cmd/cloudemu made once per test process with the caller's Go settings.
func binary(tb testing.TB) string {
	tb.Helper()

	if p := os.Getenv(envBin); p != "" {
		abs, err := filepath.Abs(p)
		if err != nil {
			tb.Fatalf("servetest: %s: %v", envBin, err)
		}

		if _, err := os.Stat(abs); err != nil { //nolint:gosec // CLOUDEMU_BIN is the developer's own setting
			tb.Fatalf("servetest: %s: %v", envBin, err)
		}

		return abs
	}

	built.once.Do(func() { built.path, built.err = buildBinary() })

	if built.err != nil {
		tb.Fatalf("servetest: build cloudemu: %v", built.err)
	}

	return built.path
}

// buildBinary builds ./cmd/cloudemu into a temp dir named after this process,
// and removes the dirs of test processes that are gone.
func buildBinary() (string, error) {
	root, err := RepoRoot()
	if err != nil {
		return "", err
	}

	removeStaleBinaries()

	dir, err := os.MkdirTemp("", binDirPrefix+strconv.Itoa(os.Getpid())+"-")
	if err != nil {
		return "", err
	}

	out := filepath.Join(dir, "cloudemu")
	args := []string{"build", "-o", out}

	if os.Getenv(envServeRace) == "1" {
		args = append(args, "-race")
	}

	// Fixed arguments, and no deadline, like go test's own build.
	cmd := exec.Command("go", append(args, "./cmd/cloudemu")...) //nolint:gosec,noctx // see above
	cmd.Dir = root

	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w\n%s", err, b)
	}

	return out, nil
}

func removeStaleBinaries() {
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		return
	}

	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), binDirPrefix)
		if !ok || !e.IsDir() {
			continue
		}

		pidText, _, _ := strings.Cut(rest, "-")

		if pid, err := strconv.Atoi(pidText); err == nil && !alive(pid) {
			_ = os.RemoveAll(filepath.Join(os.TempDir(), e.Name()))
		}
	}
}

// alive reports whether a process with this pid exists.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)

	return err == nil || errors.Is(err, syscall.EPERM)
}
