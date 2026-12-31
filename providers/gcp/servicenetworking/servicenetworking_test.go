package servicenetworking

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/servicenetworking/driver"
)

const (
	testService = "servicenetworking.googleapis.com"
	testNetwork = "projects/p/global/networks/a"
)

func newMock() *Mock { return New(config.NewOptions(config.WithProjectID("home"))) }

func list(t *testing.T, m *Mock, network string) []driver.Connection {
	t.Helper()

	conns, err := m.ListConnections(t.Context(), network)
	if err != nil {
		t.Fatal(err)
	}

	return conns
}

func TestConnectionLifecycle(t *testing.T) {
	m := newMock()

	cfg := driver.ConnectionConfig{Service: testService, Network: testNetwork, ReservedPeeringRanges: []string{"r1"}}

	c, err := m.Connect(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	if c.Service != "services/"+testService || c.Peering != driver.PeeringName || c.Network != testNetwork {
		t.Errorf("connection = %+v, want service, peering and network", c)
	}

	// Neither the caller's input nor the reply share memory with the state.
	cfg.ReservedPeeringRanges[0], c.ReservedPeeringRanges[0] = "x", "x"

	if got := list(t, m, testNetwork); len(got) != 1 || got[0].ReservedPeeringRanges[0] != "r1" {
		t.Errorf("stored = %+v, want range r1", got)
	}

	list(t, m, testNetwork)[0].ReservedPeeringRanges[0] = "changed"

	if _, err := m.UpdateConnection(t.Context(), driver.ConnectionConfig{Service: testService, Network: testNetwork}); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("remove without force: %v, want failed precondition", err)
	}

	if got := list(t, m, testNetwork)[0].ReservedPeeringRanges; !slices.Equal(got, []string{"r1"}) {
		t.Errorf("after rejected update = %v, want [r1]", got)
	}

	if _, err := m.UpdateConnection(t.Context(), driver.ConnectionConfig{
		Service: testService, Network: testNetwork, ReservedPeeringRanges: []string{"r2", "r3"}, Update: &driver.UpdateOptions{Force: true},
	}); err != nil {
		t.Fatal(err)
	}

	if got := list(t, m, testNetwork); len(got) != 1 || !slices.Equal(got[0].ReservedPeeringRanges, []string{"r2", "r3"}) {
		t.Errorf("after update = %+v, want ranges r2 and r3", got)
	}

	if _, err := m.Connect(t.Context(), driver.ConnectionConfig{Service: testService, Network: "projects/p/global/networks/0"}); err != nil {
		t.Fatal(err)
	}

	if got := list(t, m, driver.AllNetworks); len(got) != 2 || got[1].Network != testNetwork {
		t.Errorf("all = %+v, want two sorted by network", got)
	}

	for range 2 { // the second delete finds nothing
		if err := m.DeleteConnection(t.Context(), testNetwork); err != nil {
			t.Fatal(err)
		}
	}

	if got := list(t, m, testNetwork); got == nil || len(got) != 0 {
		t.Errorf("after delete = %#v, want an empty list", got)
	}
}

func TestConnectionRulesThroughDriver(t *testing.T) {
	var api driver.ServiceNetworking = newMock()
	ctx := t.Context()
	cfg := driver.ConnectionConfig{Service: testService, Network: testNetwork, ReservedPeeringRanges: []string{"r1"}}

	if _, err := api.UpdateConnection(ctx, cfg); !cerrors.IsNotFound(err) {
		t.Fatalf("update missing connection = %v, want not found", err)
	}

	if _, err := api.Connect(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	cfg.ReservedPeeringRanges = []string{"r2"}
	if _, err := api.Connect(ctx, cfg); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("replace on create = %v, want failed precondition", err)
	}

	cfg.Update = &driver.UpdateOptions{UpdateMask: []string{"unknown"}}
	if _, err := api.UpdateConnection(ctx, cfg); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("unknown mask = %v, want invalid argument", err)
	}

	cfg.Update = &driver.UpdateOptions{UpdateMask: []string{"network"}, Force: true}

	got, err := api.UpdateConnection(ctx, cfg)
	if err != nil || !slices.Equal(got.ReservedPeeringRanges, []string{"r1"}) {
		t.Fatalf("unmasked ranges = %+v, %v, want r1", got, err)
	}

	if err := api.DeleteServiceConnection(ctx, testService, "-", ""); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("delete without network = %v, want invalid argument", err)
	}
}

func TestConnectionOperations(t *testing.T) {
	m := newMock()
	cfg := driver.ConnectionConfig{Service: testService, Network: testNetwork}
	conn := &driver.Connection{Network: testNetwork, Peering: driver.PeeringName}

	created, ok1 := m.connectOperation(t.Context(), cfg, conn)
	updated, ok2 := m.updateConnectionOperation(t.Context(), cfg, conn)
	deleted, ok3 := m.deleteConnectionOperation(t.Context(), "global/networks/b")

	if !ok1 || !ok2 || !ok3 {
		t.Fatal("a call left no operation")
	}

	if created.Type != "create" || updated.Type != "update" || deleted.Type != "delete" || created.Name == updated.Name {
		t.Errorf("operations = %+v, %+v, %+v", created, updated, deleted)
	}

	if !strings.HasPrefix(created.Name, "operations/sn-") || created.Service != driver.OperationService ||
		created.Parent != "projects/p" || created.Target != testNetwork {
		t.Errorf("create operation = %+v", created)
	}

	var got driver.Connection
	if err := json.Unmarshal(created.Result, &got); err != nil || got.Network != testNetwork {
		t.Errorf("result = %s, %v; want the connection", created.Result, err)
	}

	if deleted.Parent != "projects/home" || deleted.Result != nil {
		t.Errorf("delete operation = %+v, want the provider's project and no result", deleted)
	}
}

// TestServiceNetworkingSnapshot checks that connections survive a snapshot
// restored over other state, with their filled-in output fields.
func TestServiceNetworkingSnapshot(t *testing.T) {
	src := newMock()

	stored, err := src.Connect(t.Context(), driver.ConnectionConfig{
		Service: testService, Network: testNetwork, ReservedPeeringRanges: []string{"r1"},
	})
	if err != nil {
		t.Fatal(err)
	}

	const otherService = "other.googleapis.com"

	other, err := src.Connect(t.Context(), driver.ConnectionConfig{
		Service: otherService, Network: testNetwork, ReservedPeeringRanges: []string{"r2"},
	})
	if err != nil {
		t.Fatal(err)
	}

	data, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newMock()
	if _, err := dst.Connect(t.Context(), driver.ConnectionConfig{Service: testService, Network: "projects/p/global/networks/gone"}); err != nil {
		t.Fatal(err)
	}

	if err := dst.Restore(t.Context(), data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if err := dst.DeleteConnection(t.Context(), testNetwork); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("ambiguous delete = %v, want invalid argument", err)
	}

	got := list(t, dst, driver.AllNetworks)
	want := []driver.Connection{*other, *stored}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after restore = %+v, want %+v", got, want)
	}

	if err := dst.DeleteServiceConnection(t.Context(), testService, driver.PeeringName, testNetwork); err != nil {
		t.Fatal(err)
	}

	if got := list(t, dst, driver.AllNetworks); !reflect.DeepEqual(got, want[:1]) {
		t.Fatalf("after delete = %+v, want %+v", got, want[:1])
	}

	if err := dst.Restore(t.Context(), snapshot.Segment{State: []byte(`{`)}); err == nil {
		t.Fatal("restore of a broken section succeeded")
	}
}

func TestRestoreNormalizesComputeURL(t *testing.T) {
	ctx := t.Context()
	const link = "https://www.googleapis.com/compute/v1/" + testNetwork
	raw, err := json.Marshal(serviceNetworkingSnapshot{
		Connections: map[string]driver.Connection{
			link: {
				Network:               link,
				Peering:               driver.PeeringName,
				ReservedPeeringRanges: []string{"r1"},
				Service:               "services/" + testService,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, deleteTarget := range []string{link, testNetwork} {
		dst := newMock()
		if err := dst.Restore(ctx, snapshot.Segment{State: raw}); err != nil {
			t.Fatalf("restore: %v", err)
		}

		for _, query := range []string{driver.AllNetworks, link, testNetwork} {
			got := list(t, dst, query)
			if len(got) != 1 || got[0].Network != testNetwork || !slices.Equal(got[0].ReservedPeeringRanges, []string{"r1"}) {
				t.Fatalf("list(%q) after restore = %+v, want single connection on %s", query, got, testNetwork)
			}
		}

		if _, err := dst.Connect(ctx, driver.ConnectionConfig{
			Service: testService, Network: testNetwork, ReservedPeeringRanges: []string{"r2"},
		}); !cerrors.IsFailedPrecondition(err) {
			t.Fatalf("conflicting create after restore = %v, want failed precondition", err)
		}

		if got := list(t, dst, driver.AllNetworks); len(got) != 1 {
			t.Fatalf("after conflicting create = %+v, want 1 connection", got)
		}

		if err := dst.DeleteServiceConnection(ctx, testService, driver.PeeringName, deleteTarget); err != nil {
			t.Fatalf("delete(%q): %v", deleteTarget, err)
		}

		if got := list(t, dst, driver.AllNetworks); len(got) != 0 {
			t.Fatalf("after delete(%q) = %+v, want none", deleteTarget, got)
		}
	}

	// If both spellings exist for the same service, the canonical key wins deterministically.
	both, err := json.Marshal(serviceNetworkingSnapshot{
		Connections: map[string]driver.Connection{
			link:        {Network: link, Peering: driver.PeeringName, ReservedPeeringRanges: []string{"old"}, Service: "services/" + testService},
			testNetwork: {Network: testNetwork, Peering: driver.PeeringName, ReservedPeeringRanges: []string{"new"}, Service: "services/" + testService},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	dst := newMock()
	if err := dst.Restore(ctx, snapshot.Segment{State: both}); err != nil {
		t.Fatalf("restore both spellings: %v", err)
	}

	if got := list(t, dst, driver.AllNetworks); len(got) != 1 || got[0].Network != testNetwork ||
		!slices.Equal(got[0].ReservedPeeringRanges, []string{"new"}) {
		t.Fatalf("list after restoring both spellings = %+v, want canonical entry with [new]", got)
	}
}

func TestConcurrentConnections(t *testing.T) {
	m := newMock()

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Go(func() {
			network := fmt.Sprintf("projects/p/global/networks/%d", i%4)

			for range 20 {
				_, _ = m.Connect(t.Context(), driver.ConnectionConfig{Service: testService, Network: network, ReservedPeeringRanges: []string{"r"}})
				_, _ = m.ListConnections(t.Context(), driver.AllNetworks)
				_, _ = snapshottest.Take(t.Context(), m, snapshot.Options{})
				_ = m.DeleteConnection(t.Context(), network)
			}
		})
	}

	wg.Wait()

	if got := list(t, m, driver.AllNetworks); len(got) != 0 {
		t.Errorf("left = %+v, want none", got)
	}
}

func TestInvalidNetworkNames(t *testing.T) {
	m := newMock()
	ctx := t.Context()

	for _, network := range []string{
		"garbage", "projects//global/networks/vpc", "projects/p/global/networks/",
		"projects/p/regions/us/networks/n", testNetwork + "/extra", "prefix/" + testNetwork,
		"https://www.googleapis.com/compute/v1/projects/p/global/subnetworks/a",
	} {
		cfg := driver.ConnectionConfig{Service: testService, Network: network}
		if _, err := m.Connect(ctx, cfg); !cerrors.IsInvalidArgument(err) {
			t.Errorf("create %q = %v, want invalid argument", network, err)
		}

		if _, err := m.UpdateConnection(ctx, cfg); !cerrors.IsInvalidArgument(err) {
			t.Errorf("update %q = %v, want invalid argument", network, err)
		}

		if _, err := m.ListConnections(ctx, network); !cerrors.IsInvalidArgument(err) {
			t.Errorf("list %q = %v, want invalid argument", network, err)
		}

		if err := m.DeleteServiceConnection(ctx, testService, "-", network); !cerrors.IsInvalidArgument(err) {
			t.Errorf("delete %q = %v, want invalid argument", network, err)
		}

		if err := m.DeleteConnection(ctx, network); !cerrors.IsInvalidArgument(err) {
			t.Errorf("network-only delete %q = %v, want invalid argument", network, err)
		}
	}

	if got := list(t, m, driver.AllNetworks); len(got) != 0 {
		t.Fatalf("invalid connections were stored: %+v", got)
	}
}

func TestNetworkSelfLink(t *testing.T) {
	ctx := t.Context()
	m := newMock()
	const link = "https://www.googleapis.com/compute/v1/" + testNetwork
	cfg := driver.ConnectionConfig{Service: testService, Network: link, ReservedPeeringRanges: []string{"r1"}}

	c, err := m.Connect(ctx, cfg)
	if err != nil || c.Network != testNetwork {
		t.Fatalf("create by URL = %+v, %v, want network %s", c, err, testNetwork)
	}

	cfg.Network = testNetwork
	cfg.ReservedPeeringRanges = []string{"r2"}
	if _, err := m.Connect(ctx, cfg); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("reconnect by name = %v, want failed precondition", err)
	}

	cfg.Network = "https://compute.googleapis.com/compute/v1/" + testNetwork
	cfg.Update = &driver.UpdateOptions{Force: true}
	if _, err := m.UpdateConnection(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	if got := list(t, m, link); len(got) != 1 || !slices.Equal(got[0].ReservedPeeringRanges, []string{"r2"}) {
		t.Fatalf("list by URL = %+v, want updated ranges", got)
	}

	if err := m.DeleteConnection(ctx, link); err != nil {
		t.Fatal(err)
	}

	if got := list(t, m, driver.AllNetworks); len(got) != 0 {
		t.Fatalf("after delete by URL = %+v, want no connections", got)
	}

	op, ok := m.deleteServiceConnectionOperation(ctx, testService, "-", link)
	if !ok || op.Target != testNetwork || op.Parent != "projects/p" {
		t.Fatalf("delete operation = %+v, want the network name and its project", op)
	}
}
