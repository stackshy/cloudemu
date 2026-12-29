package compute

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// replacementOf is the replacement that changes nothing on an instance.
func replacementOf(t *testing.T, m *Mock, id string) *driver.GCPInstanceReplacement {
	t.Helper()

	inst := describeOne(t, t.Context(), m, id)
	in := &driver.GCPInstanceReplacement{
		GCPInstanceExtras: driver.GCPInstanceExtrasOf(inst.Tags),
		Name:              inst.Tags[driver.GCPNameTag],
		Fingerprint:       driver.GCPInstanceFingerprint(&inst),
		Disks:             driver.GCPInstanceDisksOf(inst.Tags),
	}

	if nic := driver.GCPInterfaceOf(&inst); nic != nil {
		in.NetworkInterfaces = []driver.GCPNetworkInterface{*nic}
	}

	return in
}

func TestReplaceInstanceRefuses(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	id := newVM(t, m, &driver.GCPNewInstance{
		Name: "vm", Hostname: "a.example.com", Disks: []driver.GCPAttachedDisk{{DeviceName: "data"}},
		AccessConfigs: []driver.GCPAccessConfig{{}},
	})

	for want, change := range map[string]func(*driver.GCPInstanceReplacement){
		"Use setName to rename":                    func(in *driver.GCPInstanceReplacement) { in.Name, in.Fingerprint = "other", "" },
		"Required field 'resource.fingerprint'":    func(in *driver.GCPInstanceReplacement) { in.Fingerprint = "" },
		"fingerprint does not match; the resource": func(in *driver.GCPInstanceReplacement) { in.Fingerprint, in.Disks = "b2xk", nil },
		"The hostname cannot be changed":           func(in *driver.GCPInstanceReplacement) { in.Hostname, in.Disks = "b.example.com", nil },
		"Disks cannot be changed with update":      func(in *driver.GCPInstanceReplacement) { in.Disks, in.NetworkInterfaces = nil, nil },
		"Network interfaces cannot be changed":     func(in *driver.GCPInstanceReplacement) { in.NetworkInterfaces, in.MachineType = nil, "none" },
		"/machineTypes/none' was not found":        func(in *driver.GCPInstanceReplacement) { in.MachineType, in.MinCPUPlatform = "none", "none" },
		"This update requires a RESTART":           func(in *driver.GCPInstanceReplacement) { in.MachineType = "e2-small" },
	} {
		in := replacementOf(t, m, id)
		change(in)

		err := m.ReplaceInstanceGCP(ctx, id, in)
		require.ErrorContains(t, err, want)

		if want[:11] == "fingerprint" {
			assert.Equal(t, netdriver.GCPReasonConditionNotMet, cerrors.ReasonOf(err))
		}
	}

	assert.Equal(t, "e2-micro", describeOne(t, ctx, m, id).InstanceType)
	assert.True(t, cerrors.IsNotFound(m.ReplaceInstanceGCP(ctx, "none", &driver.GCPInstanceReplacement{})))
}

func TestReplaceInstanceReplaces(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	id := newVM(t, m, &driver.GCPNewInstance{
		Name: "vm", Labels: map[string]string{"old": "1"}, DeletionProtection: true,
	})

	in := replacementOf(t, m, id)
	in.Labels, in.NetworkTags = map[string]string{"new": "2"}, []string{"web"}
	in.Metadata = []driver.GCPMetadataItem{{Key: "k", Value: "v"}}
	require.NoError(t, m.ReplaceInstanceGCP(ctx, id, in), "no restart is needed")

	got := describeOne(t, ctx, m, id)
	assert.Equal(t, driver.StateRunning, got.State)
	assert.Equal(t, "2", got.Tags["new"])
	assert.NotContains(t, got.Tags, "old")
	assert.NotContains(t, got.Tags, driver.GCPDeletionProtectionTag)
	assert.JSONEq(t, `[{"key":"k","value":"v"}]`, got.Tags[driver.GCPMetadataTag])
	assert.Equal(t, []string{"web"}, got.NetworkTags)

	assert.Error(t, m.ReplaceInstanceGCP(ctx, id, in), "the fingerprint is the old one")

	in = replacementOf(t, m, id)
	in.MachineType, in.MostDisruptiveAction = "zones/"+testZone+"/machineTypes/e2-small", "restart"
	in.ServiceAccounts = []driver.GCPServiceAccount{{Email: "a@b", Scopes: []string{"s"}}}
	require.NoError(t, m.ReplaceInstanceGCP(ctx, id, in))

	got = describeOne(t, ctx, m, id)
	assert.Equal(t, driver.StateRunning, got.State, "restarted")
	assert.Equal(t, "e2-small", got.InstanceType)
	assert.Equal(t, []string{"a@b"}, got.ServiceAccounts)

	require.NoError(t, m.StopInstances(ctx, []string{id}))

	in = replacementOf(t, m, id)
	in.MachineType = "e2-medium"
	require.NoError(t, m.ReplaceInstanceGCP(ctx, id, in))
	assert.Equal(t, driver.StateStopped, describeOne(t, ctx, m, id).State, "a stopped instance stays stopped")
}

// Of the callers that read the same fingerprint, one wins.
func TestReplaceInstanceRace(t *testing.T) {
	m := newTestMock()
	id := newVM(t, m, &driver.GCPNewInstance{Name: "vm"})
	machines := []string{"e2-small", "e2-medium", "e2-standard-2", "e2-standard-4"}
	errs := make([]error, len(machines))

	changes := make([]*driver.GCPInstanceReplacement, len(machines))

	for i, machine := range machines {
		changes[i] = replacementOf(t, m, id)
		changes[i].MachineType, changes[i].MostDisruptiveAction = machine, "RESTART"
	}

	var wg sync.WaitGroup

	for i, in := range changes {
		wg.Go(func() { errs[i] = m.ReplaceInstanceGCP(t.Context(), id, in) })
	}

	wg.Wait()

	won := 0

	for _, err := range errs {
		if err == nil {
			won++
		}
	}

	assert.Equal(t, 1, won, "%v", errs)
}

func TestNetworkInterfaceChangeNamesTheCurrentOne(t *testing.T) {
	ctx := t.Context()
	m, _ := newDefaultNetCompute(t)

	inst, err := launch(m, &driver.InstanceConfig{})
	require.NoError(t, err)

	good := driver.GCPInterfaceOf(&inst).Fingerprint()
	set := map[string]string{driver.GCPNICTag: `{"stackType":"IPV4_IPV6"}`}

	for want, ref := range map[string]driver.GCPInterfaceRef{
		"No such network interface":                                   {Name: "nic1"},
		"Required field 'fingerprint' not specified":                  {Name: "nic0"},
		"network interface fingerprint does not match; the resource ": {Name: "nic0", Fingerprint: "b2xk"},
	} {
		u := &driver.GCPInstanceUpdate{Set: set, Interface: &ref}
		assert.ErrorContains(t, m.UpdateInstanceGCP(ctx, inst.ID, u), want)

		u.SubnetworkID = "none"
		assert.ErrorContains(t, m.MoveInstanceNICGCP(ctx, inst.ID, u), want)
	}

	u := &driver.GCPInstanceUpdate{Set: set, Interface: &driver.GCPInterfaceRef{Name: "nic0", Fingerprint: good}}
	require.NoError(t, m.UpdateInstanceGCP(ctx, inst.ID, u))
	require.Error(t, m.UpdateInstanceGCP(ctx, inst.ID, u), "the interface changed")

	other := "nic1"
	assert.ErrorContains(t, m.UpdateAccessConfigGCP(ctx, inst.ID, &driver.GCPAccessConfig{Interface: &other}), "No such network interface")
}

func TestDeleteDiskInUseNamesTheInstance(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	id := newVM(t, m, &driver.GCPNewInstance{Name: "vm"})
	disk := newDisk(t, m, &driver.GCPNewDisk{Name: "d", Zone: testZone})
	require.NoError(t, m.AttachDiskGCP(ctx, id, disk.ID, "d", false))

	err := m.DeleteVolume(ctx, disk.ID)
	used, ok := cerrors.DetailOf[netdriver.GCPInUse](err)
	require.True(t, ok, "%v", err)

	scope := "projects/test-project/zones/" + testZone
	assert.Equal(t, netdriver.GCPInUse{Kind: "disk", Resource: scope + "/disks/d", User: scope + "/instances/vm"}, used)
	assert.Equal(t, netdriver.GCPReasonResourceInUse, cerrors.ReasonOf(err))
	assert.Equal(t, "The disk resource '"+used.Resource+"' is already being used by '"+used.User+"'", cerrors.Message(err))

	require.NoError(t, m.DetachVolume(ctx, disk.ID, id, "d"))
	require.NoError(t, m.DeleteVolume(ctx, disk.ID))
}

func TestAttachDiskDefaultDevice(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	id := newVM(t, m, &driver.GCPNewInstance{Name: "vm", Disks: []driver.GCPAttachedDisk{{Boot: true}}})

	attach := func(name, device string) string {
		vol := newDisk(t, m, &driver.GCPNewDisk{Name: name, Zone: testZone})
		require.NoError(t, m.AttachDiskGCP(ctx, id, vol.ID, device, false))

		return vol.ID
	}

	device := func(volumeID string) string {
		vols, err := m.DescribeVolumes(ctx, []string{volumeID})
		require.NoError(t, err)
		require.Len(t, vols, 1)

		return vols[0].Device
	}

	boot, first := attach("a", ""), attach("b", "")
	named, taken := attach("c", "persistent-disk-4"), attach("d", "")
	assert.Equal(t, "vm", device(boot))
	assert.Equal(t, "persistent-disk-1", device(first))
	assert.Equal(t, "persistent-disk-4", device(named))
	assert.Equal(t, "persistent-disk-3", device(taken))
	assert.Equal(t, "persistent-disk-5", device(attach("e", "")), "a used name is skipped")

	vol := newDisk(t, m, &driver.GCPNewDisk{Name: "f", Zone: testZone})
	assert.True(t, cerrors.IsNotFound(m.AttachDiskGCP(ctx, "none", vol.ID, "", false)))
}

// Disks attached at the same time get different default names.
func TestAttachDiskDefaultDeviceRace(t *testing.T) {
	ctx := t.Context()
	m := newTestMock()
	id := newVM(t, m, &driver.GCPNewInstance{Name: "vm"})

	var wg sync.WaitGroup

	for _, name := range []string{"a", "b", "c", "d", "e"} {
		vol := newDisk(t, m, &driver.GCPNewDisk{Name: name, Zone: testZone})

		wg.Go(func() { assert.NoError(t, m.AttachDiskGCP(ctx, id, vol.ID, "", false)) })
	}

	wg.Wait()

	vols, err := m.DescribeVolumes(ctx, nil)
	require.NoError(t, err)

	names := map[string]bool{}
	for i := range vols {
		names[vols[i].Device] = true
	}

	assert.Len(t, names, 5)
}
