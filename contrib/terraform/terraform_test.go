// Package terraform_test drives a real OpenTofu (or Terraform) binary against
// CloudEmu, the way a user runs it: against an in-process wire server and
// against `cloudemu serve` (the binary, or the Docker image with
// CLOUDEMU_IMAGE). TestTerraformLifecycle runs every fixture through its whole
// lifecycle; the load-bearing assertion is that every plan after an apply,
// an update, an import, a restore or a restart reports no changes. A change
// means a read did not round-trip what was written (a perpetual diff).
package terraform_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/servetest/rowset"
)

const (
	envTFLeg       = "CLOUDEMU_TF_LEG"
	envPluginCache = "TF_PLUGIN_CACHE_DIR"
	lockFile       = ".terraform.lock.hcl"
)

// tfBinary prefers OpenTofu (the licensing-safe default) and falls back to
// Terraform. With neither installed the test skips, or fails when
// CLOUDEMU_REQUIRE_TOOLS lists tofu (the CI Terraform legs).
func tfBinary(t *testing.T) string {
	t.Helper()

	for _, name := range []string{"tofu", "terraform"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}

	return servetest.RequireTool(t, "tofu")
}

// onTFHalf skips a row of the other half when CLOUDEMU_TF_LEG names half a leg.
func onTFHalf(t *testing.T, row string) {
	t.Helper()

	if _, half := rowset.CutHalf(os.Getenv(envTFLeg)); !rowset.InHalf(half, row) {
		servetest.SkipOtherLeg(t, "the other half with "+row, envTFLeg+"="+os.Getenv(envTFLeg))
	}
}

// onTFLeg skips a test of another Terraform leg when CLOUDEMU_TF_LEG names
// one. Unset runs every leg.
func onTFLeg(t *testing.T, leg string) {
	t.Helper()

	if want, _ := tfLegEnv(t); want != "" && want != leg {
		servetest.SkipOtherLeg(t, "Terraform leg "+leg, envTFLeg+"="+os.Getenv(envTFLeg))
	}
}

// onTFBackend skips a backend that CLOUDEMU_TF_LEG leaves to another leg.
func onTFBackend(t *testing.T, b backend) {
	t.Helper()

	if _, want := tfLegEnv(t); want != "" && want != b {
		servetest.SkipOtherLeg(t, "backend "+string(b), envTFLeg+"="+os.Getenv(envTFLeg))
	}
}

// tfLegEnv reads CLOUDEMU_TF_LEG: a leg (aws), or a leg and one backend
// (aws-serve), or a half of that (aws-serve-1), when CI splits a leg's rows to
// keep each job short.
func tfLegEnv(t *testing.T) (string, backend) {
	t.Helper()

	leg, b, ok := splitTFLeg(os.Getenv(envTFLeg))
	if !ok {
		t.Fatalf("%s=%q: want <leg>, <leg>-<backend> or <leg>-<backend>-<half> with a backend of %v", envTFLeg, os.Getenv(envTFLeg), allBackends())
	}

	return leg, b
}

// splitTFLeg splits a CLOUDEMU_TF_LEG value without its half; the backend is
// empty when the value names only a leg.
func splitTFLeg(v string) (string, backend, bool) {
	v, _ = rowset.CutHalf(v)

	leg, b, cut := strings.Cut(v, "-")
	if !cut {
		return leg, "", true
	}

	return leg, backend(b), slices.Contains(allBackends(), backend(b))
}

// copyFixture copies the .tf files, the packages (.zip) and the committed
// dependency lock file of fixtures/<name> into a fresh temp workdir.
func copyFixture(t *testing.T, name string) string {
	t.Helper()

	src := filepath.Join("fixtures", name)
	dst := t.TempDir()

	entries, err := os.ReadDir(src)
	require.NoError(t, err)

	for _, e := range entries {
		if e.IsDir() || (!strings.HasSuffix(e.Name(), ".tf") && !strings.HasSuffix(e.Name(), ".zip") && e.Name() != lockFile) {
			continue
		}

		b, rerr := os.ReadFile(filepath.Join(src, e.Name()))
		require.NoError(t, rerr)
		require.NoError(t, os.WriteFile(filepath.Join(dst, e.Name()), b, 0o600))
	}

	return dst
}

// pluginCacheDir is TF_PLUGIN_CACHE_DIR when set (CI caches it keyed on the
// lock files), else a stable per-user dir, so repeated runs reuse the
// downloaded providers.
func pluginCacheDir(t *testing.T) string {
	t.Helper()

	dir := os.Getenv(envPluginCache)
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "cloudemu-tf-plugin-cache")
	}

	require.NoError(t, os.MkdirAll(dir, 0o755))

	return dir
}
