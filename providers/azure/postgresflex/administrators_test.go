package postgresflex

import (
	"context"
	"fmt"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func serversMock(t *testing.T, names ...string) *Mock {
	t.Helper()

	m := newTestMock()

	for _, name := range names {
		_, err := m.CreateInstance(context.Background(), rdsdriver.InstanceConfig{ID: name, SKUTier: "GeneralPurpose"})
		requireNoError(t, err)
	}

	return m
}

func addReplicas(t *testing.T, m *Mock, source string, names ...string) {
	t.Helper()

	for _, name := range names {
		_, err := m.CreateInstance(context.Background(), rdsdriver.InstanceConfig{ID: name, ReadReplicaSource: source})
		requireNoError(t, err)
	}
}

func TestServerAdministrators(t *testing.T) {
	ctx := context.Background()
	m := serversMock(t, "srv", "srv2")
	cfg := rdsdriver.ServerAdministratorConfig{Server: "srv", ObjectID: "AAAA-1", PrincipalName: "dba",
		PrincipalType: "Group", TenantID: "t1"}

	_, err := m.SetServerAdministrator(ctx, cfg)
	requireNoError(t, err)

	got, err := m.GetServerAdministrator(ctx, "srv", "aaaa-1")
	requireNoError(t, err)
	assertEqual(t, "dba", got.PrincipalName)

	for name, bad := range map[string]rdsdriver.ServerAdministratorConfig{
		"no name":  {Server: "srv", ObjectID: "x"},
		"bad type": {Server: "srv", ObjectID: "x", PrincipalName: "n", PrincipalType: "Robot"},
	} {
		if _, err := m.SetServerAdministrator(ctx, bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s: %v", name, err)
		}
	}

	cfg.Server = "none"
	if _, err := m.SetServerAdministrator(ctx, cfg); !cerrors.IsNotFound(err) {
		t.Errorf("missing server: %v", err)
	}

	list, err := m.ListServerAdministrators(ctx, "srv2")
	requireNoError(t, err)
	assertEqual(t, 0, len(list))

	requireNoError(t, m.DeleteServerAdministrator(ctx, "srv", "AAAA-1"))

	if err := m.DeleteServerAdministrator(ctx, "srv", "AAAA-1"); !cerrors.IsNotFound(err) {
		t.Errorf("second delete: %v", err)
	}
}

func TestVirtualEndpoints(t *testing.T) {
	ctx := context.Background()
	m := serversMock(t, "main", "stranger")
	addReplicas(t, m, "main", "replica", "other")

	cfg := rdsdriver.VirtualEndpointConfig{Server: "main", Name: "ve-1", EndpointType: "ReadWrite", Members: []string{"replica"}}

	e, err := m.SetVirtualEndpoint(ctx, cfg)
	requireNoError(t, err)
	assertEqual(t, "[main replica]", fmt.Sprint(e.Members))
	assertEqual(t, "ve-1.writer.postgres.database.azure.com", e.Hosts[1])

	e.Members[0] = "changed" // a caller's copy

	for name, bad := range map[string]rdsdriver.VirtualEndpointConfig{
		"short name":     {Server: "main", Name: "ab", EndpointType: "ReadWrite"},
		"trailing dash":  {Server: "main", Name: "abc-", EndpointType: "ReadWrite"},
		"type":           {Server: "main", Name: "ve-1", EndpointType: "ReadOnly"},
		"unknown member": {Server: "main", Name: "ve-1", EndpointType: "ReadWrite", Members: []string{"none"}},
		"not a replica":  {Server: "main", Name: "ve-1", EndpointType: "ReadWrite", Members: []string{"stranger"}},
		"on a replica":   {Server: "replica", Name: "ve-3", EndpointType: "ReadWrite"},
		"two members":    {Server: "main", Name: "ve-1", EndpointType: "ReadWrite", Members: []string{"replica", "other"}},
	} {
		if _, err := m.SetVirtualEndpoint(ctx, bad); armCode(err) != "InvalidParameterValue" {
			t.Errorf("%s: %v", name, err)
		}
	}

	for name, taken := range map[string]rdsdriver.VirtualEndpointConfig{
		"second on the server": {Server: "main", Name: "ve-2", EndpointType: "ReadWrite"},
		"name of another":      {Server: "stranger", Name: "VE-1", EndpointType: "ReadWrite"},
	} {
		if _, err := m.SetVirtualEndpoint(ctx, taken); !cerrors.IsAlreadyExists(err) {
			t.Errorf("%s: %v", name, err)
		}
	}

	e, err = m.UpdateVirtualEndpoint(ctx, rdsdriver.VirtualEndpointConfig{Server: "main", Name: "ve-1", Members: []string{"other"}})
	requireNoError(t, err)
	assertEqual(t, "[main other]", fmt.Sprint(e.Members))

	// Deleting the read target leaves the listener on the primary.
	requireNoError(t, m.DeleteInstance(ctx, "other"))

	e, err = m.GetVirtualEndpoint(ctx, "main", "ve-1")
	requireNoError(t, err)
	assertEqual(t, "[main]", fmt.Sprint(e.Members))

	if _, err := m.UpdateVirtualEndpoint(ctx, rdsdriver.VirtualEndpointConfig{Server: "main", Name: "none"}); !cerrors.IsNotFound(err) {
		t.Errorf("update of a missing endpoint: %v", err)
	}
}

func TestChildrenFollowServerAndSnapshot(t *testing.T) {
	ctx := context.Background()
	src := serversMock(t, "srv", "srv2")

	for _, server := range []string{"srv", "srv2"} {
		_, err := src.SetServerAdministrator(ctx, rdsdriver.ServerAdministratorConfig{Server: server, ObjectID: "o", PrincipalName: "p"})
		requireNoError(t, err)

		_, err = src.SetVirtualEndpoint(ctx, rdsdriver.VirtualEndpointConfig{Server: server, Name: "ve-" + server, EndpointType: "ReadWrite"})
		requireNoError(t, err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	requireNoError(t, err)

	m := newTestMock()
	requireNoError(t, m.Restore(ctx, data))
	requireNoError(t, m.DeleteInstance(ctx, "srv"))

	assertEqual(t, 1, m.administrators.Len())
	assertEqual(t, 1, m.virtualEndpoints.Len())

	_, err = m.GetVirtualEndpoint(ctx, "srv2", "ve-srv2")
	requireNoError(t, err)

	// A server recreated under the same name starts empty.
	_, err = m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "srv"})
	requireNoError(t, err)

	admins, err := m.ListServerAdministrators(ctx, "srv")
	requireNoError(t, err)
	assertEqual(t, 0, len(admins))
}

func TestCheckServerName(t *testing.T) {
	m := serversMock(t, "taken")

	for name, want := range map[string]string{"free": "", "taken": "AlreadyExists", "ab": "Invalid", "Upper": "Invalid"} {
		res, err := m.CheckServerName(context.Background(), name, "Microsoft.DBforPostgreSQL/flexibleServers")
		requireNoError(t, err)

		if res.Reason != want || res.Available != (want == "") {
			t.Errorf("CheckServerName(%q) = %+v, want reason %q", name, res, want)
		}
	}
}

// TestConcurrentChildren writes, reads and cascades at the same time, for the
// race detector.
func TestConcurrentChildren(t *testing.T) {
	ctx := context.Background()
	m := serversMock(t, "main", "replica")

	var wg sync.WaitGroup

	for i := range 16 {
		wg.Go(func() {
			id := fmt.Sprintf("o%d", i)
			_, _ = m.SetServerAdministrator(ctx, rdsdriver.ServerAdministratorConfig{Server: "main", ObjectID: id, PrincipalName: id})
			_, _ = m.SetVirtualEndpoint(ctx, rdsdriver.VirtualEndpointConfig{Server: "main", Name: "ve-1",
				EndpointType: "ReadWrite", Members: []string{"replica"}})
			_, _ = m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "main", Name: "work_mem", Value: "8192"})
			_, _ = m.ListVirtualEndpoints(ctx, "main")
			_, _ = m.ListConfigurations(ctx, "main")
			_, _ = m.ListServerAdministrators(ctx, "main")
			_, _ = snapshottest.Take(ctx, m, snapshot.Options{})
			_ = m.RebootInstance(ctx, "main")

			if i == 8 {
				_ = m.DeleteInstance(ctx, "replica")
			}
		})
	}

	wg.Wait()

	admins, err := m.ListServerAdministrators(ctx, "main")
	requireNoError(t, err)
	assertEqual(t, 16, len(admins))
}
