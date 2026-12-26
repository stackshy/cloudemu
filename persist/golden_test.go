package persist_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// goldenSnapshot reads the golden state
// (cmd/cloudemu/testdata/state_golden.json) and returns it with a clock that
// stands at the time it was taken, so nothing in it has expired, and with a
// cluster CA that has its private key.
func goldenSnapshot(t *testing.T) (*persist.Capture, config.Clock) {
	t.Helper()

	f, err := os.Open(filepath.Join("..", "cmd", "cloudemu", "testdata", "state_golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	snap, err := persist.ReadBundle(f)
	if err != nil {
		t.Fatal(err)
	}

	taken, err := time.Parse(time.RFC3339, snap.Meta.CreatedAt)
	if err != nil {
		t.Fatalf("golden state: meta.createdAt: %v", err)
	}

	if snap.Providers["kubernetes"]["pki"], err = servetest.FreshClusterCA(taken); err != nil {
		t.Fatal(err)
	}

	return snap, config.NewFakeClock(taken)
}

// goldenTargets builds fresh AWS, Azure, GCP and OCI providers with opts and
// a Kubernetes data plane and returns their services, keyed as serve keys them.
func goldenTargets(t *testing.T, snap *persist.Capture, opts ...config.Option) map[string]persist.Services {
	t.Helper()

	aws, azure, gcp, oci := cloudemu.NewAWS(opts...), cloudemu.NewAzure(opts...), cloudemu.NewGCP(opts...), cloudemu.NewOCI(opts...)

	t.Cleanup(func() {
		for _, c := range []interface{ Close() error }{aws, azure, gcp, oci} {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		}
	})

	global, regional, err := snapshot.Discover(aws)
	if err != nil {
		t.Fatal(err)
	}

	k8s, err := kubernetes.NewTargets(true, opts...).Services()
	if err != nil {
		t.Fatal(err)
	}

	targets := map[string]persist.Services{
		"aws":           global,
		"aws@us-east-1": regional,
		"azure":         snapServices(t, azure),
		"gcp":           snapServices(t, gcp),
		"kubernetes":    k8s,
		"oci":           snapServices(t, oci),
	}

	for key := range snap.Providers {
		if targets[key] == nil {
			t.Fatalf("golden provider %q has no target here: add it", key)
		}
	}

	return targets
}
