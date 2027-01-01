package filestore

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/filestore/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func newTestMock(t *testing.T) *Mock {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(clock)))
}

const testParent = "projects/p/locations/us-central1"

func testInstance(id string) *driver.InstanceConfig {
	return &driver.InstanceConfig{
		Name: testParent + "/instances/" + id, Tier: driver.TierBasicHDD, Labels: map[string]string{"env": "rt"},
		FileShares: []driver.FileShare{{Name: "share1", CapacityGb: 1024, NFSExportOptions: []driver.NFSExport{{
			IPRanges: []string{"10.0.0.0/24"},
		}}}},
		Networks: []driver.Network{{Network: "default"}},
	}
}

// TestFilestoreSnapshot checks that an instance and the address counter
// survive a snapshot restored into a fresh backend.
func TestFilestoreSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newTestMock(t)

	const name = testParent + "/instances/a"

	created, err := src.CreateInstance(ctx, testInstance("a"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newTestMock(t)
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.GetInstance(ctx, name)
	if err != nil {
		t.Fatalf("get after restore: %v", err)
	}

	if !reflect.DeepEqual(got, created) {
		t.Fatalf("after restore = %+v, want %+v", got, created)
	}

	if !dst.Owns(name) || !dst.OwnsAnyIn(testParent) {
		t.Fatal("restored backend does not own the instance")
	}

	next, err := dst.CreateInstance(ctx, testInstance("b"))
	if err != nil {
		t.Fatalf("create after restore: %v", err)
	}

	if a, b := created.Networks[0].IPAddresses[0], next.Networks[0].IPAddresses[0]; a == b {
		t.Fatalf("address %s handed out twice: the counter was not restored", a)
	}
}

// TestFilestoreCopies checks that a caller cannot change stored state
// through a returned or passed-in instance.
func TestFilestoreCopies(t *testing.T) {
	m := newTestMock(t)

	in := testInstance("a")

	got, err := m.CreateInstance(t.Context(), in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	in.Labels["env"] = "changed"
	got.FileShares[0].NFSExportOptions[0].IPRanges[0] = "changed"

	again, err := m.GetInstance(t.Context(), in.Name)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if again.Labels["env"] != "rt" || again.FileShares[0].NFSExportOptions[0].IPRanges[0] != "10.0.0.0/24" {
		t.Fatalf("stored instance changed through a copy: %+v", again)
	}
}

// TestCreateInstanceDefaults: the provider fills in the state, the time, an
// address and every default a caller leaves out.
func TestCreateInstanceDefaults(t *testing.T) {
	m := newTestMock(t)

	cfg := testInstance("a")
	cfg.Networks = append(cfg.Networks, driver.Network{Network: "other", ReservedIPRange: "10.9.0.0/29"})

	got, err := m.CreateInstance(t.Context(), cfg)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if got.State != driver.StateReady || !got.CreateTime.Equal(m.clock.Now()) {
		t.Errorf("state %q, created %v; want READY at the clock's time", got.State, got.CreateTime)
	}

	if o := got.FileShares[0].NFSExportOptions[0]; o.AccessMode != "READ_WRITE" || o.SquashMode != "NO_ROOT_SQUASH" {
		t.Errorf("export option = %+v", o)
	}

	for i, ip := range []string{"10.0.0.1", "10.9.0.2"} {
		n := got.Networks[i]
		if n.ConnectMode != "DIRECT_PEERING" || !reflect.DeepEqual(n.Modes, []string{"MODE_IPV4"}) ||
			!reflect.DeepEqual(n.IPAddresses, []string{ip}) {
			t.Errorf("network %d = %+v, want address %s and the defaults", i, n, ip)
		}
	}
}

func TestInstanceErrors(t *testing.T) {
	ctx := t.Context()
	m := newTestMock(t)

	if _, err := m.CreateInstance(ctx, testInstance("a")); err != nil {
		t.Fatalf("create: %v", err)
	}

	badName, noTier, badTier := testInstance("b"), testInstance("b"), testInstance("b")
	badName.Name, noTier.Tier, badTier.Tier = "b", "", "GOLD"

	create := func(cfg *driver.InstanceConfig) error {
		_, err := m.CreateInstance(ctx, cfg)
		return err
	}
	restore := func(id, share, backup string) error {
		_, err := m.RestoreInstance(ctx, driver.RestoreConfig{
			Name: testParent + "/instances/" + id, FileShare: share, SourceBackup: backup,
		})

		return err
	}
	_, getErr := m.GetInstance(ctx, "none")
	_, updateErr := m.UpdateInstance(ctx, "none", &driver.InstancePatch{})

	for name, tc := range map[string]struct {
		err  error
		want cerrors.Code
	}{
		"create twice":           {create(testInstance("a")), cerrors.AlreadyExists},
		"create without a name":  {create(badName), cerrors.InvalidArgument},
		"create without a tier":  {create(noTier), cerrors.InvalidArgument},
		"create unknown tier":    {create(badTier), cerrors.InvalidArgument},
		"get missing":            {getErr, cerrors.NotFound},
		"update missing":         {updateErr, cerrors.NotFound},
		"delete missing":         {m.DeleteInstance(ctx, "none"), cerrors.NotFound},
		"restore missing":        {restore("none", "share1", "b1"), cerrors.NotFound},
		"restore unknown share":  {restore("a", "none", "b1"), cerrors.InvalidArgument},
		"restore without backup": {restore("a", "share1", ""), cerrors.InvalidArgument},
	} {
		if cerrors.GetCode(tc.err) != tc.want {
			t.Errorf("%s: %v, want %v", name, tc.err, tc.want)
		}
	}
}

// TestUpdateListDeleteInstance: an update writes only its masked fields, a
// list is ordered and scoped to its parent, and a delete leaves the rest.
func TestUpdateListDeleteInstance(t *testing.T) {
	ctx := t.Context()
	m := newTestMock(t)

	for _, id := range []string{"b", "a"} {
		if _, err := m.CreateInstance(ctx, testInstance(id)); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}

	name := testParent + "/instances/a"

	got, err := m.UpdateInstance(ctx, name, &driver.InstancePatch{
		Description: "new", SetDescription: true, Labels: map[string]string{"ignored": "yes"},
		FileShares: []driver.FileShare{{Name: "share1", CapacityGb: 2048}}, SetFileShares: true,
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	if got.Description != "new" || got.Labels["env"] != "rt" || got.FileShares[0].CapacityGb != 2048 {
		t.Errorf("after update = %+v", got)
	}

	list, err := m.ListInstances(ctx, testParent)
	if err != nil || len(list) != 2 || list[0].Name != name {
		t.Errorf("list = %+v, %v; want a and b", list, err)
	}

	if list, err := m.ListInstances(ctx, "projects/p/locations/us"); err != nil || len(list) != 0 {
		t.Errorf("list of another location = %+v, %v; want none", list, err)
	}

	if err := m.DeleteInstance(ctx, name); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if m.Owns(name) || !m.Owns(testParent+"/instances/b") {
		t.Error("the delete did not remove a, or removed b")
	}
}

// TestInstanceOperations: each marked method describes its operation, with the
// instance as its result except for a delete.
func TestInstanceOperations(t *testing.T) {
	ctx := t.Context()
	m := newTestMock(t)

	inst, err := m.CreateInstance(ctx, testInstance("a"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	for verb, describe := range map[string]func() (opdriver.Start, bool){
		"create":  func() (opdriver.Start, bool) { return m.createInstanceOperation(ctx, nil, inst) },
		"update":  func() (opdriver.Start, bool) { return m.updateInstanceOperation(ctx, "", nil, inst) },
		"restore": func() (opdriver.Start, bool) { return m.restoreInstanceOperation(ctx, driver.RestoreConfig{}, inst) },
		"delete":  func() (opdriver.Start, bool) { return m.deleteInstanceOperation(ctx, inst.Name) },
	} {
		s, ok := describe()
		if !ok || s.Type != verb || s.Service != "file" || s.Parent != testParent || s.Target != inst.Name ||
			!strings.HasPrefix(s.Name, testParent+"/operations/operation-") {
			t.Errorf("%s: %+v, %v", verb, s, ok)
		}

		if verb == "delete" {
			if s.Result != nil {
				t.Errorf("delete: result = %s, want none", s.Result)
			}

			continue
		}

		var res driver.Instance
		if err := json.Unmarshal(s.Result, &res); err != nil || !reflect.DeepEqual(&res, inst) {
			t.Errorf("%s: result = %s, %v; want the instance", verb, s.Result, err)
		}
	}
}

// TestConcurrentInstanceWrites: under -race, writers and readers of one
// instance never share its maps and slices.
func TestConcurrentInstanceWrites(t *testing.T) {
	ctx := t.Context()
	m := newTestMock(t)

	inst, err := m.CreateInstance(ctx, testInstance("a"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			got, err := m.UpdateInstance(ctx, inst.Name, &driver.InstancePatch{
				Labels: map[string]string{"env": "new"}, SetLabels: true,
			})
			if err != nil {
				t.Errorf("update: %v", err)
				return
			}

			got.Labels["mine"] = "yes"
		})
		wg.Go(func() {
			list, err := m.ListInstances(ctx, testParent)
			if err != nil || len(list) != 1 {
				t.Errorf("list = %+v, %v", list, err)
				return
			}

			list[0].FileShares[0].Name = "mine"
		})
	}

	wg.Wait()

	got, err := m.GetInstance(ctx, inst.Name)
	if err != nil || len(got.Labels) != 1 || got.FileShares[0].Name != "share1" {
		t.Errorf("after the writes = %+v, %v", got, err)
	}
}
