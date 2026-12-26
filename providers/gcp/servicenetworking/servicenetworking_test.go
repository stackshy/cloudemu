package servicenetworking

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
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

	if _, err := m.UpdateConnection(t.Context(), driver.ConnectionConfig{
		Service: testService, Network: testNetwork, ReservedPeeringRanges: []string{"r2", "r3"},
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

	data, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newMock()
	if _, err := dst.Connect(t.Context(), driver.ConnectionConfig{Service: testService, Network: "gone"}); err != nil {
		t.Fatal(err)
	}

	if err := dst.Restore(t.Context(), data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got := list(t, dst, driver.AllNetworks)
	if len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(*stored) {
		t.Fatalf("after restore = %+v, want [%+v]", got, *stored)
	}

	if err := dst.Restore(t.Context(), snapshot.Segment{State: []byte(`{`)}); err == nil {
		t.Fatal("restore of a broken section succeeded")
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
