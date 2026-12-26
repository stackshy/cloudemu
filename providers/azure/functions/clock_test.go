package functions

import (
	"context"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestTimestampsUseConfiguredClock locks LastModified to the configured
// clock: with a fake clock pinned to 2025-01-01, function timestamps must
// not leak wall-clock time.
func TestTimestampsUseConfiguredClock(t *testing.T) {
	m := newTestMock()

	fn, err := m.CreateFunction(context.Background(), driver.FunctionConfig{Name: "clock-fn", Runtime: "r1"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := time.Parse(time.RFC3339, fn.LastModified)
	if err != nil {
		t.Fatalf("LastModified %q not RFC3339: %v", fn.LastModified, err)
	}

	want := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("LastModified = %v, want fake-clock time %v (wall clock leaked)", got, want)
	}
}

// TestSnapshotKeepsLastModified: only a change of the site moves the
// last-modified time; a read or a restore does not.
func TestSnapshotKeepsLastModified(t *testing.T) {
	const site = "clock-site"

	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk)))

	if _, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: site}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.UpsertSiteMeta(ctx, driver.SiteMeta{Name: site, Subscription: "s", ResourceGroup: "rg"}); err != nil {
		t.Fatal(err)
	}

	modified := func(m *Mock) string {
		fn, err := m.GetFunction(ctx, site)
		if err != nil {
			t.Fatal(err)
		}

		return fn.LastModified
	}

	changes := map[string]func() (*driver.SiteMeta, error){
		"stop": func() (*driver.SiteMeta, error) { return m.SetSiteState(ctx, "s", "rg", site, "Stopped") },
		"app settings": func() (*driver.SiteMeta, error) {
			return m.UpdateAppSettings(ctx, "s", "rg", site, map[string]string{"A": "1"})
		},
		"publishing": func() (*driver.SiteMeta, error) { return m.SetPublishingPolicy(ctx, "s", "rg", site, "ftp", false) },
	}
	for name, change := range changes {
		clk.Advance(time.Minute)

		if _, err := change(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if got, want := modified(m), clk.Now().UTC().Format(time.RFC3339); got != want {
			t.Errorf("after %s: LastModified = %s, want %s", name, got, want)
		}
	}

	want := modified(m)

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatal(err)
	}

	clk.Advance(time.Hour)

	dst := New(config.NewOptions(config.WithClock(clk)))
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	if got := modified(dst); got != want {
		t.Errorf("after restore: LastModified = %s, want %s", got, want)
	}
}
