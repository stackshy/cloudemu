package compute

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const testZone = "us-central1-a"

func newDisk(t *testing.T, m *Mock, d *driver.GCPNewDisk) *driver.VolumeInfo {
	t.Helper()

	cfg, err := m.NewDiskGCP(t.Context(), d)
	require.NoError(t, err)

	vol, err := m.CreateVolume(t.Context(), *cfg)
	require.NoError(t, err)

	return vol
}

func newVM(t *testing.T, m *Mock, i *driver.GCPNewInstance) string {
	t.Helper()

	i.Zone, i.InstanceType = testZone, "e2-micro"

	cfg, err := m.NewInstanceGCP(t.Context(), i)
	require.NoError(t, err)

	out, err := m.RunInstances(t.Context(), *cfg, 1)
	require.NoError(t, err)

	return out[0].ID
}

func TestNewDiskAndSnapshotGCP(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	vol := newDisk(t, m, &driver.GCPNewDisk{Name: "blank", Zone: testZone})
	assert.Equal(t, 500, vol.Size, "the default of pd-standard")

	refused := map[string]*driver.GCPNewDisk{
		"disk name required":            {Zone: testZone},
		"disk blank already exists":     {Name: "blank", Zone: testZone},
		"/zones/mars-1a' was not found": {Name: "d", Zone: "mars-1a"},
		"/diskTypes/none' was not":      {Name: "d", Zone: testZone, Type: "none"},
		"/global/images/none' was":      {Name: "d", Zone: testZone, SourceImage: "global/images/none"},
		"/global/snapshots/none' was":   {Name: "d", Zone: testZone, SourceSnapshot: "global/snapshots/none"},
	}
	for want, d := range refused {
		_, err := m.NewDiskGCP(ctx, d)
		assert.ErrorContains(t, err, want)
	}

	snapCfg, err := m.NewSnapshotGCP(ctx, &driver.GCPNewSnapshot{Name: "snap", SourceDisk: "zones/" + testZone + "/disks/blank"})
	require.NoError(t, err)
	_, err = m.CreateSnapshot(ctx, *snapCfg)
	require.NoError(t, err)

	for want, s := range map[string]*driver.GCPNewSnapshot{
		"snapshot name required":       {},
		"snapshot snap already exists": {Name: "snap", SourceDisk: "x"},
		"sourceDisk is required":       {Name: "s"},
		"disks/none' was not found":    {Name: "s", SourceDisk: "zones/a/disks/none"},
	} {
		_, err = m.NewSnapshotGCP(ctx, s)
		assert.ErrorContains(t, err, want)
	}

	assert.Equal(t, 500, newDisk(t, m, &driver.GCPNewDisk{Name: "copy", Zone: testZone, SourceSnapshot: "global/snapshots/snap"}).Size)

	_, err = m.NewDiskGCP(ctx, &driver.GCPNewDisk{Name: "small", Zone: testZone, SourceSnapshot: "global/snapshots/snap", SizeGb: 10})
	assert.ErrorContains(t, err, "cannot be smaller than the source size (500 GB)")

	assert.True(t, cerrors.IsInvalidArgument(m.ResizeVolumeGCP(ctx, vol.ID, 10)), "a disk does not shrink")
	require.NoError(t, m.ResizeVolumeGCP(ctx, vol.ID, 600))
}

func TestNewImageGCP(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	newDisk(t, m, &driver.GCPNewDisk{Name: "root", Zone: testZone, SizeGb: 30})

	cfg, err := m.NewImageGCP(ctx, &driver.GCPNewImage{Name: "img", SourceDisk: "zones/" + testZone + "/disks/root"})
	require.NoError(t, err)
	assert.Equal(t, "30", cfg.Tags[driver.GCPImageDiskSizeGbTag])

	_, err = m.CreateImage(ctx, *cfg)
	require.NoError(t, err)

	for want, i := range map[string]*driver.GCPNewImage{
		"image name required":                           {},
		"image img already exists":                      {Name: "img", RawDisk: true},
		"Required field 'resource.sourceDisk'":          {Name: "i"},
		"/disks/none' was not found":                    {Name: "i", SourceDisk: "zones/" + testZone + "/disks/none"},
		"/global/images/family/none' was not found":     {Name: "i", SourceImage: "global/images/family/none"},
		"Invalid value for field 'resource.name': 'I_'": {Name: "I_", RawDisk: true},
	} {
		_, err = m.NewImageGCP(ctx, i)
		assert.ErrorContains(t, err, want)
	}

	assert.Equal(t, 30, newDisk(t, m, &driver.GCPNewDisk{Name: "from", Zone: testZone, SourceImage: "global/images/img"}).Size)

	d, err := m.NewInstanceDiskGCP(ctx, "boot", testZone, &driver.GCPAttachedDisk{InitializeParams: &driver.GCPDiskInitializeParams{
		SourceImage: "projects/debian-cloud/global/images/family/debian-12",
	}})
	require.NoError(t, err)
	assert.Contains(t, d.Tags[driver.GCPDiskSourceImageTag], "https://www.googleapis.com/compute/v1/projects/debian-cloud/global/images/debian-12-")
}

func TestNewInstanceGCPRefusals(t *testing.T) {
	m := newTestMock()

	newVM(t, m, &driver.GCPNewInstance{Name: "vm"})

	valid := func() *driver.GCPNewInstance {
		return &driver.GCPNewInstance{
			InstanceConfig: driver.InstanceConfig{InstanceType: "e2-micro"}, Name: "new", Zone: testZone,
		}
	}

	for want, edit := range map[string]func(*driver.GCPNewInstance){
		"instance name required":            func(i *driver.GCPNewInstance) { i.Name = "" },
		"/instances/vm' already exists":     func(i *driver.GCPNewInstance) { i.Name = "vm" },
		"/zones/mars-1a' was not found":     func(i *driver.GCPNewInstance) { i.Zone = "mars-1a" },
		"Required field 'resource.machineT": func(i *driver.GCPNewInstance) { i.InstanceType = "" },
		"/machineTypes/none' was not found": func(i *driver.GCPNewInstance) { i.InstanceType = "none" },
		"disk none not found": func(i *driver.GCPNewInstance) {
			i.Disks = []driver.GCPAttachedDisk{{Source: "zones/" + testZone + "/disks/none"}}
		},
	} {
		i := valid()
		edit(i)

		_, err := m.NewInstanceGCP(t.Context(), i)
		assert.ErrorContains(t, err, want)
	}
}

func TestNormalizeSchedulingGCP(t *testing.T) {
	m := newTestMock()
	yes := true

	regular, err := m.NormalizeSchedulingGCP(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, driver.GCPSchedulingOf(nil), regular)

	spot, err := m.NormalizeSchedulingGCP(t.Context(), &driver.GCPScheduling{ProvisioningModel: "SPOT", InstanceTerminationAction: "STOP"})
	require.NoError(t, err)
	assert.False(t, *spot.AutomaticRestart)
	assert.Equal(t, "TERMINATE", spot.OnHostMaintenance)

	for _, bad := range []*driver.GCPScheduling{
		{ProvisioningModel: "NONE"},
		{OnHostMaintenance: "NONE"},
		{ProvisioningModel: "SPOT", InstanceTerminationAction: "NONE"},
		{InstanceTerminationAction: "STOP"},
		{Preemptible: true, AutomaticRestart: &yes},
		{Preemptible: true, OnHostMaintenance: "MIGRATE"},
	} {
		_, err = m.NormalizeSchedulingGCP(t.Context(), bad)
		assert.True(t, cerrors.IsInvalidArgument(err), "%+v: %v", bad, err)
	}
}

func TestDeleteInterfaceAccessConfigGCP(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	id := newVM(t, m, &driver.GCPNewInstance{
		Name: "vm", AccessConfigs: []driver.GCPAccessConfig{{Name: "external"}},
	})

	_, err := m.DeleteInterfaceAccessConfigGCP(ctx, testZone, "vm", "nic99", "external")
	require.True(t, cerrors.IsInvalidArgument(err))
	require.ErrorContains(t, err, "nic99")

	inst, err := m.FindInstanceGCP(ctx, "vm", testZone)
	require.NoError(t, err)
	configs := driver.GCPAccessConfigsOf(inst.Tags)
	require.Len(t, configs, 1)
	assert.Equal(t, "external", configs[0].Name)

	gotID, err := m.DeleteInterfaceAccessConfigGCP(ctx, testZone, "vm", "nic0", "external")
	require.NoError(t, err)
	assert.Equal(t, id, gotID)

	inst, err = m.FindInstanceGCP(ctx, "vm", testZone)
	require.NoError(t, err)
	assert.Empty(t, driver.GCPAccessConfigsOf(inst.Tags))
}

func TestInstanceSettingsGCP(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	id := newVM(t, m, &driver.GCPNewInstance{
		Name: "vm", AccessConfigs: []driver.GCPAccessConfig{{}}, DeletionProtection: true,
		Disks: []driver.GCPAttachedDisk{{DeviceName: "data"}},
	})
	spot := json.RawMessage(`{"provisioningModel":"SPOT"}`)
	on := true

	deviceErr := func(device string) error {
		_, err := m.DiskOfDeviceGCP(ctx, id, device)
		return err
	}

	running := map[string]func() error{
		"before the machine type can be changed":  func() error { return m.SetMachineTypeGCP(ctx, id, "e2-small") },
		"before its preemptibility or provisi":    func() error { return m.SetSchedulingGCP(ctx, id, spot) },
		"before its shielded instance config can": func() error { return m.UpdateShieldedConfigGCP(ctx, id, &driver.GCPShieldedConfig{}) },
		"before its name can be changed":          func() error { return m.RenameInstanceGCP(ctx, id, "vm", "new") },
		"Must match the instance's current name":  func() error { return m.RenameInstanceGCP(ctx, id, "other", "new") },
		"deviceName is required":                  func() error { return m.DetachDeviceGCP(ctx, id, "") },
		"no attached disk with deviceName none":   func() error { return m.DetachDeviceGCP(ctx, id, "none") },
		"Required field 'deviceName'":             func() error { return deviceErr("") },
		"No disk with this device name":           func() error { return deviceErr("none") },
		"accessConfig is required":                func() error { return m.DeleteAccessConfigGCP(ctx, id, "") },
		"no accessConfig named none":              func() error { return m.DeleteAccessConfigGCP(ctx, id, "none") },
		"deletionProtection field set to true":    func() error { return m.RemoveInstance(ctx, id) },
	}
	for want, call := range running {
		assert.ErrorContains(t, call(), want)
	}

	require.NoError(t, m.SetDiskAutoDeleteGCP(ctx, dataDisk(t, m, id), id, true))
	require.NoError(t, m.UpdateAccessConfigGCP(ctx, id, &driver.GCPAccessConfig{SetPublicPtr: true}))
	require.ErrorContains(t, m.AddAccessConfigGCP(ctx, id, &driver.GCPAccessConfig{Name: "second"}),
		"At most one access config")

	inst, err := m.FindInstanceGCP(ctx, "vm", testZone)
	require.NoError(t, err)

	acs := driver.GCPAccessConfigsOf(inst.Tags)
	require.Len(t, acs, 1)
	assert.True(t, acs[0].SetPublicPtr)
	assert.Equal(t, "External NAT", acs[0].Name)
	assert.True(t, driver.GCPDisksOf(inst.Tags)[0].AutoDelete)

	require.NoError(t, m.StopInstances(ctx, []string{id}))
	require.NoError(t, m.SetMachineTypeGCP(ctx, id, "zones/z/machineTypes/e2-small"))
	require.NoError(t, m.SetSchedulingGCP(ctx, id, spot))
	require.NoError(t, m.UpdateShieldedConfigGCP(ctx, id, &driver.GCPShieldedConfig{EnableSecureBoot: &on}))
	require.NoError(t, m.RenameInstanceGCP(ctx, id, "vm", "new"))
	require.NoError(t, m.DetachDeviceGCP(ctx, id, "data"))
	require.NoError(t, m.DeleteAccessConfigGCP(ctx, id, "External NAT"))

	inst, err = m.FindInstanceGCP(ctx, "new", testZone)
	require.NoError(t, err)
	assert.Equal(t, "e2-small", inst.InstanceType)
	assert.Equal(t, "TERMINATE", driver.GCPSchedulingOf(inst.Tags).OnHostMaintenance)
	assert.True(t, *driver.GCPShieldedConfigOf(inst.Tags).EnableSecureBoot)
	assert.True(t, *driver.GCPShieldedConfigOf(inst.Tags).EnableVtpm)
	assert.Empty(t, driver.GCPDisksOf(inst.Tags))
	assert.Empty(t, driver.GCPAccessConfigsOf(inst.Tags))

	// Deleting the project takes a protected instance too.
	require.NoError(t, m.removeInstance(context.Background(), id))
}

func TestTemplateAndGroupNeedTheirFieldsInABody(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	err := m.CreateInstanceTemplateGCP(ctx, driver.GCPInstanceTemplate{Name: "t", Spec: json.RawMessage(`{"name":"t"}`)})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)

	err = m.CreateInstanceGroupManagerGCP(ctx, driver.GCPInstanceGroupManager{Name: "g", Zone: testZone, Spec: json.RawMessage(`{"name":"g"}`)})
	assert.Equal(t, "required", cerrors.ReasonOf(err), "%v", err)
}

func TestKnownGCPZone(t *testing.T) {
	for zone, want := range map[string]bool{
		testZone: true, "us-central1-e": false, "us-central1": false, "us-central1-": false, "us-central1-ab": false, "": false,
	} {
		assert.Equal(t, want, driver.KnownGCPZone(zone), zone)
	}
}

// TestConcurrentInstanceEditsGCP: edits of the same instance lose none of each
// other.
// dataDisk returns the id of the disk the instance has as "data".
func dataDisk(t *testing.T, m *Mock, instanceID string) string {
	t.Helper()

	id, err := m.DiskOfDeviceGCP(t.Context(), instanceID, "data")
	assert.NoError(t, err)

	return id
}

func TestConcurrentInstanceEditsGCP(t *testing.T) {
	const workers = 20

	m := newTestMock()
	ctx := t.Context()
	id := newVM(t, m, &driver.GCPNewInstance{Name: "vm", Disks: []driver.GCPAttachedDisk{{DeviceName: "data"}}})

	var (
		wg    sync.WaitGroup
		added atomic.Int32
	)

	for w := range workers {
		wg.Go(func() {
			// An interface takes one access config, so one caller wins.
			if m.AddAccessConfigGCP(ctx, id, &driver.GCPAccessConfig{Name: fmt.Sprintf("ac%d", w)}) == nil {
				added.Add(1)
			}

			assert.NoError(t, m.SetDiskAutoDeleteGCP(ctx, dataDisk(t, m, id), id, w%2 == 0))

			_, err := m.FindInstanceGCP(ctx, "vm", testZone)
			assert.NoError(t, err)
		})
	}

	wg.Wait()

	inst, err := m.FindInstanceGCP(ctx, "vm", testZone)
	require.NoError(t, err)
	assert.EqualValues(t, 1, added.Load())
	assert.Len(t, driver.GCPAccessConfigsOf(inst.Tags), 1)
	assert.Len(t, driver.GCPDisksOf(inst.Tags), 1)
}

func TestNewImageGCPDiskByProjectNumber(t *testing.T) {
	m := newTestMock()
	m.SetProjectNumberResolver(func(n string) (string, bool) { return "test-project", n == "42" })

	newDisk(t, m, &driver.GCPNewDisk{Name: "root", Zone: testZone, SizeGb: 30})

	cfg, err := m.NewImageGCP(t.Context(),
		&driver.GCPNewImage{Name: "img", SourceDisk: "projects/42/zones/" + testZone + "/disks/root"})
	require.NoError(t, err)
	assert.Equal(t, "30", cfg.Tags[driver.GCPImageDiskSizeGbTag])
}
