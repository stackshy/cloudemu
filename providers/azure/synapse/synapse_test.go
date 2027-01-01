package synapse

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

const wsID = "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Synapse/workspaces/Lake"

func wsRef() driver.WorkspaceRef {
	return driver.WorkspaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "Lake"}
}

func ptr[T any](v T) *T { return &v }

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, what string, got, want any) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

func assertNotFound(t *testing.T, what string, err error, reason, msg string) {
	t.Helper()

	if !cerrors.IsNotFound(err) || cerrors.ReasonOf(err) != reason || cerrors.Message(err) != msg {
		t.Errorf("%s: error %v (reason %q), want NotFound %q (reason %q)", what, err, cerrors.ReasonOf(err), msg, reason)
	}
}

func newWithWorkspace(t *testing.T) *Mock {
	t.Helper()

	m := New()

	_, created, err := m.CreateOrUpdateWorkspace(context.Background(), wsRef(), &driver.WorkspaceInput{Location: "eastus"})
	requireNoError(t, err)
	assertEqual(t, "created", created, true)

	return m
}

func TestWorkspaceLifecycle(t *testing.T) {
	ctx := context.Background()
	m := New()

	in := &driver.WorkspaceInput{
		Location: "eastus", Tags: map[string]string{"env": "prod"}, Identity: json.RawMessage(`{"type":"SystemAssigned"}`),
		DefaultDataLakeStorage: &driver.DataLakeStorage{AccountURL: "https://lake", CreateManagedPrivateEndpoint: ptr(true)},
		SQLAdministratorLogin:  "admin", ManagedResourceGroupName: "mrg", ManagedVirtualNetwork: "default", PublicNetworkAccess: "Enabled",
	}

	ws, created, err := m.CreateOrUpdateWorkspace(ctx, wsRef(), in)
	requireNoError(t, err)
	assertEqual(t, "created", created, true)

	want := &driver.Workspace{
		ID: wsID, Subscription: "sub", ResourceGroup: "rg", Name: "Lake", Location: "eastus",
		Tags: map[string]string{"env": "prod"}, Identity: json.RawMessage(`{"type":"SystemAssigned"}`),
		DefaultDataLakeStorage: &driver.DataLakeStorage{AccountURL: "https://lake", CreateManagedPrivateEndpoint: ptr(true)},
		SQLAdministratorLogin:  "admin", ManagedResourceGroupName: "mrg", ManagedVirtualNetwork: "default", PublicNetworkAccess: "Enabled",
		ProvisioningState: "Succeeded",
		ConnectivityEndpoints: map[string]string{
			"web": "https://web.azuresynapse.net?workspace=lake", "dev": "https://lake.dev.azuresynapse.net",
			"sqlOnDemand": "lake-ondemand.sql.azuresynapse.net", "sql": "lake.sql.azuresynapse.net",
		},
		WorkspaceUID: workspaceUID(wsRef()),
	}
	assertEqual(t, "workspace", ws, want)

	// Neither the request nor a reply shares memory with the store.
	in.Tags["env"], in.Identity[0], *in.DefaultDataLakeStorage.CreateManagedPrivateEndpoint = "x", 'x', false
	ws.Tags["env"], ws.ConnectivityEndpoints["sql"] = "y", "y"
	got, err := m.GetWorkspace(ctx, driver.WorkspaceRef{Subscription: "SUB", ResourceGroup: "RG", Name: "LAKE"})
	requireNoError(t, err)
	assertEqual(t, "workspace read back", got, want)

	got, err = m.UpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{PublicNetworkAccess: "Disabled", SQLAdministratorLogin: "other"})
	requireNoError(t, err)

	want.PublicNetworkAccess = "Disabled"
	assertEqual(t, "workspace after a one-field update", got, want)

	got, err = m.UpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{
		Location: "westus", Tags: map[string]string{"a": "b"}, Identity: json.RawMessage(`{"type":"None"}`),
		DefaultDataLakeStorage: &driver.DataLakeStorage{Filesystem: "fs"}, ManagedResourceGroupName: "m2", ManagedVirtualNetwork: "v2",
	})
	requireNoError(t, err)

	want.Location, want.Tags, want.Identity = "westus", map[string]string{"a": "b"}, json.RawMessage(`{"type":"None"}`)
	want.DefaultDataLakeStorage = &driver.DataLakeStorage{Filesystem: "fs"}
	want.ManagedResourceGroupName, want.ManagedVirtualNetwork = "m2", "v2"
	assertEqual(t, "workspace after a full update", got, want)

	got, created, err = m.CreateOrUpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{Location: "westus"})
	requireNoError(t, err)
	assertEqual(t, "created on a replace", created, false)
	assertEqual(t, "tags after a replace", len(got.Tags), 0)

	for _, want := range []bool{true, false} {
		existed, err := m.DeleteWorkspace(ctx, wsRef())
		requireNoError(t, err)
		assertEqual(t, "existed", existed, want)
	}

	_, err = m.GetWorkspace(ctx, wsRef())
	assertNotFound(t, "get a deleted workspace", err, "", "workspace not found: Lake")

	_, err = m.UpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{})
	assertNotFound(t, "update a deleted workspace", err, "", "workspace not found: Lake")
}

func TestListAndPurgeByResourceGroup(t *testing.T) {
	ctx := context.Background()
	m := New()

	for _, ref := range []driver.WorkspaceRef{
		{Subscription: "sub", ResourceGroup: "rg1", Name: "b"},
		{Subscription: "sub", ResourceGroup: "rg1", Name: "a"},
		{Subscription: "sub", ResourceGroup: "rg2", Name: "c"},
		{Subscription: "sub2", ResourceGroup: "rg1", Name: "d"},
	} {
		_, _, err := m.CreateOrUpdateWorkspace(ctx, ref, &driver.WorkspaceInput{})
		requireNoError(t, err)
	}

	names := func(sub, rg string) string {
		list, err := m.ListWorkspaces(ctx, sub, rg)
		requireNoError(t, err)

		out := make([]string, 0, len(list))
		for i := range list {
			out = append(out, list[i].Name)
		}

		return strings.Join(out, ",")
	}

	assertEqual(t, "subscription list", names("SUB", ""), "a,b,c")
	assertEqual(t, "group list", names("sub", "RG1"), "a,b")

	requireNoError(t, m.Purge(ctx, scope.Scope{Subscription: "sub", ResourceGroup: "RG1"}))
	assertEqual(t, "after the purge", names("sub", ""), "c")
	assertEqual(t, "other subscription after the purge", names("sub2", ""), "d")
}

func TestSQLPoolLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)

	pool, err := m.CreateOrUpdateSQLPool(ctx, wsRef(), "DW", &driver.SQLPoolInput{
		Location: "eastus", Tags: map[string]string{"a": "b"}, SKU: &driver.SKU{Name: "DW100c", Capacity: ptr[int32](1)},
		Collation: "c1", MaxSizeBytes: ptr[int64](10), CreateMode: "Default", StorageAccountType: "GRS",
	})
	requireNoError(t, err)

	want := &driver.SQLPool{
		ID: wsID + "/sqlPools/DW", Name: "DW", Location: "eastus", Tags: map[string]string{"a": "b"},
		SKU: &driver.SKU{Name: "DW100c", Capacity: ptr[int32](1)}, Collation: "c1", MaxSizeBytes: ptr[int64](10),
		CreateMode: "Default", StorageAccountType: "GRS", ProvisioningState: "Succeeded", Status: "Online",
		Encryption: "Disabled", GeoBackup: "Enabled",
	}
	assertEqual(t, "SQL pool", pool, want)

	pool, err = m.PauseSQLPool(ctx, wsRef(), "dw")
	requireNoError(t, err)

	want.Status = "Paused"
	assertEqual(t, "paused SQL pool", pool, want)

	pool, err = m.UpdateSQLPool(ctx, wsRef(), "dw", &driver.SQLPoolInput{SKU: &driver.SKU{Name: "DW200c"}})
	requireNoError(t, err)

	want.SKU = &driver.SKU{Name: "DW200c"}
	assertEqual(t, "SQL pool after a one-field update", pool, want)

	pool, err = m.UpdateSQLPool(ctx, wsRef(), "dw", &driver.SQLPoolInput{
		Location: "westus", Tags: map[string]string{}, Collation: "c2", MaxSizeBytes: ptr[int64](20),
		CreateMode: "Restore", StorageAccountType: "LRS",
	})
	requireNoError(t, err)

	want.Location, want.Tags, want.Collation, want.MaxSizeBytes = "westus", map[string]string{}, "c2", ptr[int64](20)
	want.CreateMode, want.StorageAccountType = "Restore", "LRS"
	assertEqual(t, "SQL pool after a full update", pool, want)

	pool, err = m.CreateOrUpdateSQLPool(ctx, wsRef(), "dw", &driver.SQLPoolInput{Location: "eastus"})
	requireNoError(t, err)
	assertEqual(t, "replaced SQL pool", pool, &driver.SQLPool{
		ID: want.ID, Name: "DW", Location: "eastus", ProvisioningState: "Succeeded", Status: "Paused",
		Encryption: "Disabled", GeoBackup: "Enabled",
	})

	pool, err = m.ResumeSQLPool(ctx, wsRef(), "dw")
	requireNoError(t, err)
	assertEqual(t, "status after a resume", pool.Status, "Online")

	list, err := m.ListSQLPools(ctx, wsRef())
	requireNoError(t, err)
	assertEqual(t, "SQL pools", list, []driver.SQLPool{*pool})

	for _, want := range []bool{true, false} {
		existed, err := m.DeleteSQLPool(ctx, wsRef(), "dw")
		requireNoError(t, err)
		assertEqual(t, "existed", existed, want)
	}
}

func TestBigDataPoolLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)
	settings := driver.BigDataPoolSettings{
		NodeCount: ptr[int32](3), NodeSize: "Small", NodeSizeFamily: "MemoryOptimized", SparkVersion: "3.3",
		AutoScale: &driver.AutoScale{Enabled: ptr(true), MinNodeCount: ptr[int32](3), MaxNodeCount: ptr[int32](9)},
		AutoPause: &driver.AutoPause{Enabled: ptr(true), DelayInMinutes: ptr[int32](15)},
	}

	in := &driver.BigDataPoolInput{Location: "eastus", Tags: map[string]string{"a": "b"}, Settings: settings.Clone()}

	_, err := m.CreateOrUpdateBigDataPool(ctx, wsRef(), "spark", in)
	requireNoError(t, err)

	want := &driver.BigDataPool{
		ID: wsID + "/bigDataPools/spark", Name: "spark", Location: "eastus", Tags: map[string]string{"a": "b"},
		Settings: settings, ProvisioningState: "Succeeded",
	}

	*in.Settings.AutoScale.MaxNodeCount = 99
	got, err := m.GetBigDataPool(ctx, wsRef(), "SPARK")
	requireNoError(t, err)
	assertEqual(t, "Spark pool", got, want)

	got, err = m.CreateOrUpdateBigDataPool(ctx, wsRef(), "SPARK", &driver.BigDataPoolInput{Location: "eastus"})
	requireNoError(t, err)

	want.Tags, want.Settings = nil, driver.BigDataPoolSettings{}
	assertEqual(t, "replaced Spark pool", got, want)

	list, err := m.ListBigDataPools(ctx, wsRef())
	requireNoError(t, err)
	assertEqual(t, "Spark pools", list, []driver.BigDataPool{*want})

	for _, want := range []bool{true, false} {
		existed, err := m.DeleteBigDataPool(ctx, wsRef(), "spark")
		requireNoError(t, err)
		assertEqual(t, "existed", existed, want)
	}
}

func TestIntegrationRuntimeLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)

	for name, tc := range map[string]struct{ properties, wantType string }{
		"hosted": {`{"type":"SelfHosted"}`, "SelfHosted"},
		"plain":  {`{}`, "Managed"},
	} {
		ir, err := m.CreateOrUpdateIntegrationRuntime(ctx, wsRef(), name, json.RawMessage(tc.properties))
		requireNoError(t, err)
		assertEqual(t, name, ir, &driver.IntegrationRuntime{
			ID: wsID + "/integrationRuntimes/" + name, Name: name, Properties: json.RawMessage(tc.properties),
		})

		status, err := m.StartIntegrationRuntime(ctx, wsRef(), name)
		requireNoError(t, err)
		assertEqual(t, name+" status", status, &driver.IntegrationRuntimeStatus{
			Name: name, Type: tc.wantType, State: "Started", WorkspaceName: "Lake",
		})
		requireNoError(t, m.StopIntegrationRuntime(ctx, wsRef(), name))
	}

	list, err := m.ListIntegrationRuntimes(ctx, wsRef())
	requireNoError(t, err)

	if len(list) != 2 || list[0].Name != "hosted" || list[1].Name != "plain" {
		t.Errorf("integration runtimes = %+v, want hosted, plain", list)
	}

	for _, want := range []bool{true, false} {
		existed, err := m.DeleteIntegrationRuntime(ctx, wsRef(), "plain")
		requireNoError(t, err)
		assertEqual(t, "existed", existed, want)
	}
}

// TestMissingWorkspaceOrChild checks an error tells a missing workspace from
// a missing child, and that a delete under a missing workspace succeeds.
func TestMissingWorkspaceOrChild(t *testing.T) {
	ctx := context.Background()
	m := newWithWorkspace(t)
	gone := driver.WorkspaceRef{Subscription: "sub", ResourceGroup: "rg", Name: "gone"}

	for _, tc := range []struct {
		name, noChild string // noChild is empty for a call that needs no child
		call          func(ws driver.WorkspaceRef) error
	}{
		{"CreateOrUpdateSQLPool", "", func(ws driver.WorkspaceRef) error {
			_, err := m.CreateOrUpdateSQLPool(ctx, ws, "p", &driver.SQLPoolInput{})
			return err
		}},
		{"UpdateSQLPool", "SQL pool not found: x", func(ws driver.WorkspaceRef) error {
			_, err := m.UpdateSQLPool(ctx, ws, "x", &driver.SQLPoolInput{})
			return err
		}},
		{"GetSQLPool", "SQL pool not found: x", func(ws driver.WorkspaceRef) error { _, err := m.GetSQLPool(ctx, ws, "x"); return err }},
		{"PauseSQLPool", "SQL pool not found: x", func(ws driver.WorkspaceRef) error { _, err := m.PauseSQLPool(ctx, ws, "x"); return err }},
		{"ResumeSQLPool", "SQL pool not found: x", func(ws driver.WorkspaceRef) error { _, err := m.ResumeSQLPool(ctx, ws, "x"); return err }},
		{"ListSQLPools", "", func(ws driver.WorkspaceRef) error { _, err := m.ListSQLPools(ctx, ws); return err }},
		{"CreateOrUpdateBigDataPool", "", func(ws driver.WorkspaceRef) error {
			_, err := m.CreateOrUpdateBigDataPool(ctx, ws, "p", &driver.BigDataPoolInput{})
			return err
		}},
		{"GetBigDataPool", "Big Data pool not found: x", func(ws driver.WorkspaceRef) error {
			_, err := m.GetBigDataPool(ctx, ws, "x")
			return err
		}},
		{"ListBigDataPools", "", func(ws driver.WorkspaceRef) error { _, err := m.ListBigDataPools(ctx, ws); return err }},
		{"CreateOrUpdateIntegrationRuntime", "", func(ws driver.WorkspaceRef) error {
			_, err := m.CreateOrUpdateIntegrationRuntime(ctx, ws, "p", nil)
			return err
		}},
		{"GetIntegrationRuntime", "integration runtime not found: x", func(ws driver.WorkspaceRef) error {
			_, err := m.GetIntegrationRuntime(ctx, ws, "x")
			return err
		}},
		{"StartIntegrationRuntime", "integration runtime not found: x", func(ws driver.WorkspaceRef) error {
			_, err := m.StartIntegrationRuntime(ctx, ws, "x")
			return err
		}},
		{"StopIntegrationRuntime", "integration runtime not found: x", func(ws driver.WorkspaceRef) error {
			return m.StopIntegrationRuntime(ctx, ws, "x")
		}},
		{"ListIntegrationRuntimes", "", func(ws driver.WorkspaceRef) error { _, err := m.ListIntegrationRuntimes(ctx, ws); return err }},
	} {
		assertNotFound(t, tc.name+" without a workspace", tc.call(gone), driver.ReasonParentNotFound, "workspace not found: gone")

		if err := tc.call(wsRef()); tc.noChild != "" {
			assertNotFound(t, tc.name+" without the child", err, "", tc.noChild)
		} else {
			requireNoError(t, err)
		}
	}

	for name, del := range map[string]func(context.Context, driver.WorkspaceRef, string) (bool, error){
		"DeleteSQLPool": m.DeleteSQLPool, "DeleteBigDataPool": m.DeleteBigDataPool, "DeleteIntegrationRuntime": m.DeleteIntegrationRuntime,
	} {
		existed, err := del(ctx, gone, "p")
		requireNoError(t, err)
		assertEqual(t, name+" without a workspace", existed, false)
	}
}

// TestSynapseSnapshot checks a workspace with a paused SQL pool, a Spark pool
// and an integration runtime reads the same after a restore.
func TestSynapseSnapshot(t *testing.T) {
	ctx := context.Background()
	src := New()

	_, _, err := src.CreateOrUpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{
		Location: "eastus", Tags: map[string]string{"env": "prod"}, SQLAdministratorLogin: "admin",
		DefaultDataLakeStorage: &driver.DataLakeStorage{AccountURL: "https://lake"},
	})
	requireNoError(t, err)

	_, err = src.CreateOrUpdateSQLPool(ctx, wsRef(), "dw", &driver.SQLPoolInput{SKU: &driver.SKU{Name: "DW100c"}})
	requireNoError(t, err)

	_, err = src.PauseSQLPool(ctx, wsRef(), "dw")
	requireNoError(t, err)

	_, err = src.CreateOrUpdateBigDataPool(ctx, wsRef(), "spark", &driver.BigDataPoolInput{
		Settings: driver.BigDataPoolSettings{NodeCount: ptr[int32](3), AutoPause: &driver.AutoPause{Enabled: ptr(true)}},
	})
	requireNoError(t, err)

	_, err = src.CreateOrUpdateIntegrationRuntime(ctx, wsRef(), "ir", json.RawMessage(`{"type":"SelfHosted"}`))
	requireNoError(t, err)

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := New()
	requireNoError(t, dst.Restore(ctx, seg))

	for name, read := range map[string]func(*Mock) (any, error){
		"workspaces":           func(m *Mock) (any, error) { return m.ListWorkspaces(ctx, "sub", "") },
		"SQL pools":            func(m *Mock) (any, error) { return m.ListSQLPools(ctx, wsRef()) },
		"Spark pools":          func(m *Mock) (any, error) { return m.ListBigDataPools(ctx, wsRef()) },
		"integration runtimes": func(m *Mock) (any, error) { return m.ListIntegrationRuntimes(ctx, wsRef()) },
	} {
		want, err := read(src)
		requireNoError(t, err)

		got, err := read(dst)
		requireNoError(t, err)
		assertEqual(t, name+" after restore", got, want)
	}

	pool, err := dst.GetSQLPool(ctx, wsRef(), "dw")
	requireNoError(t, err)
	assertEqual(t, "status after restore", pool.Status, "Paused")
}

// TestRestoreWithoutChildMaps checks a workspace whose collections the
// snapshot leaves out still takes new children, and broken state is an error.
func TestRestoreWithoutChildMaps(t *testing.T) {
	ctx := context.Background()
	m := New()

	requireNoError(t, m.Restore(ctx, snapshot.Segment{}))
	requireNoError(t, m.Restore(ctx, snapshot.Segment{State: json.RawMessage(
		`{"sub/rg/lake":{"workspace":{"id":"` + wsID + `","subscription":"sub","resourceGroup":"rg","name":"Lake"}}}`)}))

	_, err := m.CreateOrUpdateSQLPool(ctx, wsRef(), "dw", &driver.SQLPoolInput{})
	requireNoError(t, err)

	_, err = m.CreateOrUpdateBigDataPool(ctx, wsRef(), "spark", &driver.BigDataPoolInput{})
	requireNoError(t, err)

	_, err = m.CreateOrUpdateIntegrationRuntime(ctx, wsRef(), "ir", nil)
	requireNoError(t, err)

	if err := m.Restore(ctx, snapshot.Segment{State: json.RawMessage(`{`)}); err == nil {
		t.Error("restore of broken state succeeded, want an error")
	}
}

// TestConcurrentCreates checks creates of one workspace and of many children
// lose no write while snapshots are taken; run with -race.
func TestConcurrentCreates(t *testing.T) {
	const n = 16

	ctx := context.Background()
	m := New()

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for i := range n {
		wg.Go(func() {
			_, isNew, err := m.CreateOrUpdateWorkspace(ctx, wsRef(), &driver.WorkspaceInput{})
			if err == nil {
				_, err = m.CreateOrUpdateSQLPool(ctx, wsRef(), "dw"+strconv.Itoa(i), &driver.SQLPoolInput{})
			}

			if err == nil {
				_, err = m.SetSQLControl(ctx, wsRef(), driver.SettingEnabled)
			}

			if err != nil {
				t.Error(err)
			}

			if isNew {
				mu.Lock()
				created++
				mu.Unlock()
			}
		})

		wg.Go(func() {
			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	pools, err := m.ListSQLPools(ctx, wsRef())
	requireNoError(t, err)
	assertEqual(t, "creates that report a new workspace", created, 1)
	assertEqual(t, "SQL pools", len(pools), n)
	assertSQLControl(t, m, "SQL control setting", driver.SettingEnabled)
}

func TestListOperations(t *testing.T) {
	m := New()

	ops, err := m.ListOperations(context.Background())
	requireNoError(t, err)

	if len(ops) == 0 {
		t.Fatal("expected non-empty operations catalog")
	}

	for i, op := range ops {
		if !strings.HasPrefix(op.Name, "Microsoft.Synapse/") {
			t.Errorf("op[%d].Name = %q, want Microsoft.Synapse/ prefix", i, op.Name)
		}

		if op.IsDataAction != "false" {
			t.Errorf("op[%d].IsDataAction = %q, want \"false\"", i, op.IsDataAction)
		}

		if op.Provider != "Microsoft.Synapse" || op.Resource == "" || op.Operation == "" || op.Description == "" {
			t.Errorf("op[%d] incomplete display metadata: %+v", i, op)
		}
	}

	origName := ops[0].Name
	ops[0].Name = "mutated"

	again, err := m.ListOperations(context.Background())
	requireNoError(t, err)

	if again[0].Name != origName {
		t.Errorf("catalog mutated via returned slice: got %q, want %q", again[0].Name, origName)
	}
}
