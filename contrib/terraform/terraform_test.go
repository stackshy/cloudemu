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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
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

// onTFLeg skips a test of another Terraform leg when CLOUDEMU_TF_LEG names
// one. Unset runs every leg.
func onTFLeg(t *testing.T, leg string) {
	t.Helper()

	if want := os.Getenv(envTFLeg); want != "" && want != leg {
		t.Skipf("Terraform leg %s, this run is %s=%s", leg, envTFLeg, want)
	}
}

// copyFixture copies the .tf files and the committed dependency lock file of
// fixtures/<name> into a fresh temp workdir.
func copyFixture(t *testing.T, name string) string {
	t.Helper()

	src := filepath.Join("fixtures", name)
	dst := t.TempDir()

	entries, err := os.ReadDir(src)
	require.NoError(t, err)

	for _, e := range entries {
		if e.IsDir() || (!strings.HasSuffix(e.Name(), ".tf") && e.Name() != lockFile) {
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
