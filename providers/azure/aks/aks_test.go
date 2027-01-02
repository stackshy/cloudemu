package aks

import (
	"context"
	"maps"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/aks/driver"
)

func newTestMock() *Mock {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(
		config.WithClock(fc),
		config.WithRegion("eastus"),
	)

	return New(opts)
}

func TestClusterLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	cluster, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Subscription:      "sub-1",
		ResourceGroup:     "rg-1",
		Name:              "k8s-prod",
		Location:          "eastus",
		KubernetesVersion: "1.29.5",
		AgentPools: []driver.AgentPoolInput{
			{Name: "system", Count: int32Ptr(2), VMSize: "Standard_D2s_v3", Mode: "System"},
		},
	})
	requireNoError(t, err)

	assertEqual(t, "k8s-prod", cluster.Name)
	assertEqual(t, "rg-1", cluster.ResourceGroup)
	assertEqual(t, "Succeeded", cluster.ProvisioningState)
	assertEqual(t, "Running", cluster.PowerState)
	assertNotEmpty(t, cluster.FQDN)
	// Real AKS FQDN shape: <dnsPrefix>-<8hexhash>.hcp.<region>.azmk8s.io.
	if !strings.HasPrefix(cluster.FQDN, "k8s-prod-dns-") ||
		!strings.HasSuffix(cluster.FQDN, ".hcp.eastus.azmk8s.io") {
		t.Fatalf("unexpected FQDN shape: %q", cluster.FQDN)
	}
	assertEqual(t, 1, len(cluster.AgentPoolNames))

	got, err := m.GetCluster(ctx, "rg-1", "k8s-prod")
	requireNoError(t, err)
	assertEqual(t, "1.29.5", got.KubernetesVersion)

	updated, err := m.UpdateClusterTags(ctx, "rg-1", "k8s-prod", map[string]string{"env": "prod"})
	requireNoError(t, err)
	assertEqual(t, "prod", updated.Tags["env"])

	list, err := m.ListClustersByResourceGroup(ctx, "rg-1")
	requireNoError(t, err)
	assertEqual(t, 1, len(list))

	requireNoError(t, m.DeleteCluster(ctx, "rg-1", "k8s-prod"))

	if _, err := m.GetCluster(ctx, "rg-1", "k8s-prod"); err == nil {
		t.Fatal("expected NotFound after delete")
	}
}

// TestListClustersResourceGroupCaseInsensitive verifies a subscription-scoped
// list with a differently-cased resource group still returns the cluster: ARM
// resource-group names are case-insensitive.
func TestListClustersResourceGroupCaseInsensitive(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Subscription:  "sub-1",
		ResourceGroup: "rg-1",
		Name:          "k8s-prod",
		Location:      "eastus",
		AgentPools:    []driver.AgentPoolInput{{Name: "system", Count: int32Ptr(1), VMSize: "Standard_D2s_v3", Mode: "System"}},
	})
	requireNoError(t, err)

	list, err := m.ListClustersByResourceGroup(ctx, "RG-1")
	requireNoError(t, err)
	assertEqual(t, 1, len(list))
	assertEqual(t, "rg-1", list[0].ResourceGroup)
}

func TestClusterRequiresName(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		ResourceGroup: "rg-1",
	}); err == nil {
		t.Fatal("expected error for missing name")
	}

	if _, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Name: "k8s-1",
	}); err == nil {
		t.Fatal("expected error for missing resource group")
	}
}

func TestAgentPoolLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
		Location:      "eastus",
	})
	requireNoError(t, err)

	pool, err := m.CreateOrUpdateAgentPool(ctx, "rg-1", "k8s-1", driver.AgentPoolInput{
		Name:   "userpool",
		Count:  int32Ptr(4),
		VMSize: "Standard_D4s_v3",
		Mode:   "User",
	})
	requireNoError(t, err)
	assertEqual(t, int32(4), pool.Count)
	assertEqual(t, "User", pool.Mode)

	// Update pool: count change.
	pool, err = m.CreateOrUpdateAgentPool(ctx, "rg-1", "k8s-1", driver.AgentPoolInput{
		Name:  "userpool",
		Count: int32Ptr(6),
	})
	requireNoError(t, err)
	assertEqual(t, int32(6), pool.Count)

	got, err := m.GetAgentPool(ctx, "rg-1", "k8s-1", "userpool")
	requireNoError(t, err)
	assertEqual(t, int32(6), got.Count)

	pools, err := m.ListAgentPools(ctx, "rg-1", "k8s-1")
	requireNoError(t, err)
	assertEqual(t, 1, len(pools))

	requireNoError(t, m.DeleteAgentPool(ctx, "rg-1", "k8s-1", "userpool"))

	if _, err := m.GetAgentPool(ctx, "rg-1", "k8s-1", "userpool"); err == nil {
		t.Fatal("expected NotFound after pool delete")
	}
}

// TestClusterStartStop exercises the power-state lifecycle: stopping a
// running cluster deallocates every agent pool alongside the control plane,
// and starting it again restores both. Both actions are idempotent.
func TestClusterStartStop(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
		Location:      "eastus",
		AgentPools: []driver.AgentPoolInput{
			{Name: "system", Count: int32Ptr(2), Mode: "System"},
		},
	})
	requireNoError(t, err)

	stopped, err := m.StopCluster(ctx, "rg-1", "k8s-1")
	requireNoError(t, err)
	assertEqual(t, "Stopped", stopped.PowerState)
	assertEqual(t, "Succeeded", stopped.ProvisioningState)

	pool, err := m.GetAgentPool(ctx, "rg-1", "k8s-1", "system")
	requireNoError(t, err)
	assertEqual(t, "Stopped", pool.PowerState)

	// Idempotent: stopping an already-stopped cluster still succeeds.
	stopped, err = m.StopCluster(ctx, "rg-1", "k8s-1")
	requireNoError(t, err)
	assertEqual(t, "Stopped", stopped.PowerState)

	started, err := m.StartCluster(ctx, "rg-1", "k8s-1")
	requireNoError(t, err)
	assertEqual(t, "Running", started.PowerState)

	pool, err = m.GetAgentPool(ctx, "rg-1", "k8s-1", "system")
	requireNoError(t, err)
	assertEqual(t, "Running", pool.PowerState)

	// Idempotent: starting an already-running cluster still succeeds.
	started, err = m.StartCluster(ctx, "rg-1", "k8s-1")
	requireNoError(t, err)
	assertEqual(t, "Running", started.PowerState)
}

func TestClusterStartStopRequiresCluster(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.StartCluster(ctx, "rg-1", "ghost"); err == nil {
		t.Fatal("expected NotFound starting a missing cluster")
	}

	if _, err := m.StopCluster(ctx, "rg-1", "ghost"); err == nil {
		t.Fatal("expected NotFound stopping a missing cluster")
	}
}

// TestDeleteAgentPoolRejectsLastSystemPool asserts AKS's invariant that every
// cluster retains at least one System-mode pool: deleting the sole System
// pool is rejected, but deleting a User pool (or a System pool when another
// System pool remains) succeeds.
func TestDeleteAgentPoolRejectsLastSystemPool(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
		AgentPools: []driver.AgentPoolInput{
			{Name: "system", Count: int32Ptr(2), Mode: "System"},
			{Name: "userpool", Count: int32Ptr(3), Mode: "User"},
		},
	})
	requireNoError(t, err)

	// Deleting the User pool is unaffected.
	requireNoError(t, m.DeleteAgentPool(ctx, "rg-1", "k8s-1", "userpool"))

	// Deleting the last System pool is rejected.
	if err := m.DeleteAgentPool(ctx, "rg-1", "k8s-1", "system"); err == nil {
		t.Fatal("expected error deleting the last System-mode pool")
	}

	if _, err := m.GetAgentPool(ctx, "rg-1", "k8s-1", "system"); err != nil {
		t.Fatalf("system pool should still exist after rejected delete: %v", err)
	}

	// A second System pool makes either one deletable.
	_, err = m.CreateOrUpdateAgentPool(ctx, "rg-1", "k8s-1", driver.AgentPoolInput{
		Name: "system2", Count: int32Ptr(1), Mode: "System",
	})
	requireNoError(t, err)

	requireNoError(t, m.DeleteAgentPool(ctx, "rg-1", "k8s-1", "system"))
}

func TestAgentPoolRequiresCluster(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateOrUpdateAgentPool(ctx, "rg-1", "ghost", driver.AgentPoolInput{
		Name: "userpool",
	}); err == nil {
		t.Fatal("expected NotFound when cluster missing")
	}
}

func TestMaintenanceConfigLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
	})
	requireNoError(t, err)

	mc, err := m.CreateOrUpdateMaintenanceConfig(ctx, "rg-1", "k8s-1", "default",
		map[string]any{"timeInWeek": []any{}})
	requireNoError(t, err)
	assertEqual(t, "default", mc.Name)

	got, err := m.GetMaintenanceConfig(ctx, "rg-1", "k8s-1", "default")
	requireNoError(t, err)
	assertEqual(t, "default", got.Name)

	configs, err := m.ListMaintenanceConfigs(ctx, "rg-1", "k8s-1")
	requireNoError(t, err)
	assertEqual(t, 1, len(configs))

	requireNoError(t, m.DeleteMaintenanceConfig(ctx, "rg-1", "k8s-1", "default"))

	if _, err := m.GetMaintenanceConfig(ctx, "rg-1", "k8s-1", "default"); err == nil {
		t.Fatal("expected NotFound after delete")
	}
}

func TestMaintenanceConfigWeekDayValidation(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
	})
	requireNoError(t, err)

	for _, day := range []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"} {
		props := map[string]any{"timeInWeek": []any{map[string]any{"day": day}}}
		if _, err := m.CreateOrUpdateMaintenanceConfig(ctx, "rg-1", "k8s-1", "valid", props); err != nil {
			t.Fatalf("CreateOrUpdateMaintenanceConfig(%q): %v", day, err)
		}
	}

	typed := map[string]any{"timeInWeek": []map[string]any{{"day": "Monday"}}}
	if _, err := m.CreateOrUpdateMaintenanceConfig(ctx, "rg-1", "k8s-1", "valid-typed", typed); err != nil {
		t.Fatalf("CreateOrUpdateMaintenanceConfig([]map[string]any): %v", err)
	}

	invalid := map[string]any{"timeInWeek": []any{map[string]any{"day": "Funday"}}}
	if _, err := m.CreateOrUpdateMaintenanceConfig(ctx, "rg-1", "k8s-1", "invalid", invalid); cerrors.GetCode(err) != cerrors.InvalidArgument {
		t.Fatalf("invalid day: err = %v, want InvalidArgument", err)
	}

	if _, err := m.GetMaintenanceConfig(ctx, "rg-1", "k8s-1", "invalid"); cerrors.GetCode(err) != cerrors.NotFound {
		t.Fatalf("invalid config should not be stored: err = %v, want NotFound", err)
	}

	for _, tc := range []struct {
		name string
		kind string
	}{
		{name: "invalid-weekly", kind: "weekly"},
		{name: "invalid-relative-monthly", kind: "relativeMonthly"},
	} {
		props := map[string]any{
			"maintenanceWindow": map[string]any{
				"schedule": map[string]any{
					tc.kind: map[string]any{"dayOfWeek": "Funday"},
				},
			},
		}
		if _, err := m.CreateOrUpdateMaintenanceConfig(ctx, "rg-1", "k8s-1", tc.name, props); cerrors.GetCode(err) != cerrors.InvalidArgument {
			t.Fatalf("%s invalid dayOfWeek: err = %v, want InvalidArgument", tc.kind, err)
		}
		if _, err := m.GetMaintenanceConfig(ctx, "rg-1", "k8s-1", tc.name); cerrors.GetCode(err) != cerrors.NotFound {
			t.Fatalf("%s invalid config should not be stored: err = %v, want NotFound", tc.kind, err)
		}
	}
}

func TestDeleteClusterCascades(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
		AgentPools: []driver.AgentPoolInput{
			{Name: "system", Count: int32Ptr(2)},
		},
	})
	requireNoError(t, err)

	_, err = m.CreateOrUpdateMaintenanceConfig(ctx, "rg-1", "k8s-1", "default",
		map[string]any{})
	requireNoError(t, err)

	requireNoError(t, m.DeleteCluster(ctx, "rg-1", "k8s-1"))

	pools, err := m.ListAgentPools(ctx, "rg-1", "k8s-1")
	if err == nil && len(pools) != 0 {
		t.Fatalf("expected pools removed on cluster delete, got %d", len(pools))
	}

	if _, err := m.GetMaintenanceConfig(ctx, "rg-1", "k8s-1", "default"); err == nil {
		t.Fatal("expected maintenance config removed on cluster delete")
	}
}

func TestRotateClusterCertificates(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
	})
	requireNoError(t, err)

	requireNoError(t, m.RotateClusterCertificates(ctx, "rg-1", "k8s-1"))

	if err := m.RotateClusterCertificates(ctx, "rg-1", "missing"); err == nil {
		t.Fatal("expected NotFound on rotate for missing cluster")
	}
}

func TestKubeconfigDataPlaneSentinel(t *testing.T) {
	m := newTestMock()
	kc := m.Kubeconfig("rg-1", "k8s-1")

	if !strings.Contains(string(kc), "AKS-DATAPLANE-NOT-IMPLEMENTED") {
		t.Fatalf("expected stub kubeconfig to mention the not-implemented sentinel, got: %s", string(kc))
	}
}

func TestListClustersAcrossResourceGroups(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{ResourceGroup: "rg-a", Name: "c1"})
	requireNoError(t, err)
	_, err = m.CreateOrUpdateCluster(ctx, driver.ClusterInput{ResourceGroup: "rg-b", Name: "c2"})
	requireNoError(t, err)

	all, err := m.ListClusters(ctx)
	requireNoError(t, err)
	assertEqual(t, 2, len(all))

	rgA, err := m.ListClustersByResourceGroup(ctx, "rg-a")
	requireNoError(t, err)
	assertEqual(t, 1, len(rgA))
}

// TestListOrderingIsDeterministic guards against memstore.Store's randomized
// map iteration leaking into list responses: a caller GETting/Listing the
// same unchanged state repeatedly must see agent pools, clusters, and
// maintenance configs in the same order every time, matching real ARM
// listings. Without the name-sort in ListAgentPools/ListClusters/
// ListClustersByResourceGroup/ListMaintenanceConfigs, this reordered on
// almost every call and looked like spurious drift to a caller diffing
// successive reads (e.g. Terraform comparing agentPoolProfiles).
func TestListOrderingIsDeterministic(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{ResourceGroup: "rg-a", Name: "zzz"})
	requireNoError(t, err)
	_, err = m.CreateOrUpdateCluster(ctx, driver.ClusterInput{ResourceGroup: "rg-a", Name: "aaa"})
	requireNoError(t, err)
	_, err = m.CreateOrUpdateCluster(ctx, driver.ClusterInput{ResourceGroup: "rg-b", Name: "mmm"})
	requireNoError(t, err)

	poolNames := []string{"pzzz", "paaa", "pmmm", "pbbb", "pyyy", "pccc"}
	for _, n := range poolNames {
		_, err := m.CreateOrUpdateAgentPool(ctx, "rg-a", "zzz", driver.AgentPoolInput{Name: n, Mode: "User"})
		requireNoError(t, err)
	}

	for _, n := range []string{"mzzz", "maaa", "mmmm"} {
		_, err := m.CreateOrUpdateMaintenanceConfig(ctx, "rg-a", "zzz", n, nil)
		requireNoError(t, err)
	}

	wantPoolOrder := sortedOrder(poolNames)
	wantClusterOrder := "rg-a/aaa,rg-a/zzz,rg-b/mmm,"
	wantRGClusterOrder := "aaa,zzz,"
	wantMaintOrder := "maaa,mmmm,mzzz,"

	for i := 0; i < 20; i++ {
		pools, err := m.ListAgentPools(ctx, "rg-a", "zzz")
		requireNoError(t, err)
		assertEqual(t, wantPoolOrder, namesOf(pools, func(p driver.AgentPool) string { return p.Name }))

		clusters, err := m.ListClusters(ctx)
		requireNoError(t, err)
		assertEqual(t, wantClusterOrder,
			namesOf(clusters, func(c driver.ManagedCluster) string { return c.ResourceGroup + "/" + c.Name }))

		rgClusters, err := m.ListClustersByResourceGroup(ctx, "rg-a")
		requireNoError(t, err)
		assertEqual(t, wantRGClusterOrder, namesOf(rgClusters, func(c driver.ManagedCluster) string { return c.Name }))

		configs, err := m.ListMaintenanceConfigs(ctx, "rg-a", "zzz")
		requireNoError(t, err)
		assertEqual(t, wantMaintOrder, namesOf(configs, func(c driver.MaintenanceConfig) string { return c.Name }))
	}
}

func sortedOrder(names []string) string {
	sorted := make([]string, len(names))
	copy(sorted, names)
	sort.Strings(sorted)

	var out string
	for _, n := range sorted {
		out += n + ","
	}

	return out
}

func namesOf[T any](items []T, key func(T) string) string {
	var out string
	for _, it := range items {
		out += key(it) + ","
	}

	return out
}

// Hand-rolled helpers per CLAUDE.md.

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, expected, actual any) {
	t.Helper()

	if expected != actual {
		t.Errorf("expected %v, got %v", expected, actual)
	}
}

func assertNotEmpty(t *testing.T, s string) {
	t.Helper()

	if s == "" {
		t.Error("expected non-empty string")
	}
}

func int32Ptr(v int32) *int32 {
	return &v
}

// TestClusterFQDNFormat verifies the FQDN carries the real AKS
// "<dnsPrefix>-<8hexhash>.hcp.<region>.azmk8s.io" host segment and that the hash
// is a stable 8-hex string that does not change across an in-place update.
func TestClusterFQDNFormat(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	c, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Subscription:  "sub-1",
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
		Location:      "westus2",
		DNSPrefix:     "myprefix",
	})
	requireNoError(t, err)

	const wantSuffix = ".hcp.westus2.azmk8s.io"
	if !strings.HasSuffix(c.FQDN, wantSuffix) {
		t.Fatalf("FQDN suffix: got %q, want ...%s", c.FQDN, wantSuffix)
	}

	host := strings.TrimSuffix(c.FQDN, wantSuffix)

	prefixAndHash := strings.TrimPrefix(host, "myprefix-")
	if prefixAndHash == host {
		t.Fatalf("FQDN missing dnsPrefix-hash segment: %q", c.FQDN)
	}

	if len(prefixAndHash) != 8 {
		t.Fatalf("FQDN hash segment length: got %d (%q), want 8", len(prefixAndHash), prefixAndHash)
	}

	for _, r := range prefixAndHash {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Fatalf("FQDN hash segment not lowercase hex: %q", prefixAndHash)
		}
	}

	// An in-place update (e.g. a tag change) must not renumber the FQDN.
	updated, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Subscription:  "sub-1",
		ResourceGroup: "rg-1",
		Name:          "k8s-1",
		Location:      "westus2",
		DNSPrefix:     "myprefix",
		Tags:          map[string]string{"env": "prod"},
	})
	requireNoError(t, err)

	if updated.FQDN != c.FQDN {
		t.Fatalf("FQDN changed across update: %q -> %q", c.FQDN, updated.FQDN)
	}
}

func TestUpdateClusterTagsOmittedKeepsTags(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := m.CreateOrUpdateCluster(ctx, driver.ClusterInput{
		Subscription:  "sub-1",
		ResourceGroup: "rg-1",
		Name:          "k8s-tags",
		Location:      "eastus",
		Tags:          map[string]string{"keep": "1"},
		AgentPools:    []driver.AgentPoolInput{{Name: "system", Count: int32Ptr(1), VMSize: "Standard_D2s_v3", Mode: "System"}},
	})
	requireNoError(t, err)

	check := func(tags map[string]string, want map[string]string) {
		t.Helper()

		updated, err := m.UpdateClusterTags(ctx, "rg-1", "k8s-tags", tags)
		requireNoError(t, err)
		if !maps.Equal(updated.Tags, want) {
			t.Fatalf("updated tags = %v, want %v", updated.Tags, want)
		}

		got, err := m.GetCluster(ctx, "rg-1", "k8s-tags")
		requireNoError(t, err)
		if !maps.Equal(got.Tags, want) {
			t.Fatalf("stored tags = %v, want %v", got.Tags, want)
		}
	}

	check(nil, map[string]string{"keep": "1"})
	check(map[string]string{"new": "2"}, map[string]string{"new": "2"})
	check(map[string]string{}, map[string]string{})
}
