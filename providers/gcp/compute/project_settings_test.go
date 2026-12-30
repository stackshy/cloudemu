package compute

import (
	"context"
	"encoding/json"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func settingsOf(t *testing.T, m *Mock, project string) *driver.GCPProjectSettings {
	t.Helper()

	st, err := m.GetProjectSettingsGCP(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}

	return st
}

func TestProjectSettingsDefaults(t *testing.T) {
	m := newTestMock()

	st := settingsOf(t, m, "p1")
	if len(st.Items) != 0 || st.NetworkTier != driver.GCPNetworkTierPremium || st.Fingerprint() == "" {
		t.Fatalf("defaults = %+v", st)
	}
}

func TestSetCommonInstanceMetadataFingerprint(t *testing.T) {
	m := newTestMock()
	items := []driver.GCPMetadataItem{{Key: "k", Value: "v"}}

	if err := m.SetCommonInstanceMetadataGCP(t.Context(), "p1", "", items); err != nil {
		t.Fatal(err)
	}

	cur := settingsOf(t, m, "p1")
	if len(cur.Items) != 1 || cur.Items[0].Value != "v" {
		t.Fatalf("items = %+v", cur.Items)
	}

	if err := m.SetCommonInstanceMetadataGCP(t.Context(), "p1", "stale", nil); cerrors.ReasonOf(err) != netdriver.GCPReasonConditionNotMet {
		t.Fatalf("stale fingerprint err = %v, want %s", err, netdriver.GCPReasonConditionNotMet)
	}

	if got := settingsOf(t, m, "p1"); len(got.Items) != 1 {
		t.Fatalf("stale write changed state: %+v", got.Items)
	}

	if err := m.SetCommonInstanceMetadataGCP(t.Context(), "p1", cur.Fingerprint(), nil); err != nil {
		t.Fatalf("matching fingerprint: %v", err)
	}

	if settingsOf(t, m, "p1").Fingerprint() == cur.Fingerprint() {
		t.Fatal("fingerprint did not change after write")
	}

	if len(settingsOf(t, m, "p2").Items) != 0 {
		t.Fatal("settings leaked across projects")
	}
}

func TestSetDefaultNetworkTier(t *testing.T) {
	m := newTestMock()

	if err := m.SetDefaultNetworkTierGCP(t.Context(), "p1", "STANDARD"); err != nil {
		t.Fatal(err)
	}

	if settingsOf(t, m, "p1").NetworkTier != "STANDARD" {
		t.Fatal("tier not stored")
	}

	if err := m.SetDefaultNetworkTierGCP(t.Context(), "p1", "BOGUS"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bogus tier err = %v", err)
	}
}

func TestProjectSettingsSurviveSnapshotRestore(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_ = m.SetCommonInstanceMetadataGCP(t.Context(), "p1", "", []driver.GCPMetadataItem{{Key: "a", Value: "b"}})
	_ = m.SetDefaultNetworkTierGCP(t.Context(), "p1", "STANDARD")
	want := settingsOf(t, m, "p1").Fingerprint()

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if !json.Valid(data.State) {
		t.Fatal("snapshot is not JSON")
	}

	m2 := newTestMock()
	if err := m2.Restore(ctx, data); err != nil {
		t.Fatal(err)
	}

	got := settingsOf(t, m2, "p1")
	if got.NetworkTier != "STANDARD" || len(got.Items) != 1 || got.Fingerprint() != want {
		t.Fatalf("restored = %+v", got)
	}
}

func TestSuspendResumeLifecycle(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img"}, 1)
	if err != nil {
		t.Fatal(err)
	}

	id := []string{insts[0].ID}
	state := func() string {
		d, _ := m.DescribeInstances(ctx, id, nil)
		return d[0].State
	}

	if err := m.ResumeInstancesGCP(ctx, id); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("resume running err = %v", err)
	}

	if err := m.SuspendInstancesGCP(ctx, id); err != nil || state() != "suspended" {
		t.Fatalf("suspend: err=%v state=%s", err, state())
	}

	if err := m.SuspendInstancesGCP(ctx, id); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("suspend suspended err = %v", err)
	}

	if err := m.StartInstances(ctx, id); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("start suspended err = %v", err)
	}

	if err := m.ResumeInstancesGCP(ctx, id); err != nil || state() != "running" {
		t.Fatalf("resume: err=%v state=%s", err, state())
	}

	if err := m.StopInstances(ctx, id); err != nil {
		t.Fatal(err)
	}

	if err := m.SuspendInstancesGCP(ctx, id); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("suspend stopped err = %v", err)
	}

	if err := m.SuspendInstancesGCP(ctx, []string{"nope"}); !cerrors.IsNotFound(err) {
		t.Fatalf("suspend missing err = %v", err)
	}
}

// Both the disk and the disk list of the instance get the flag.
func TestSetDiskAutoDeleteGCPKeepsTheListInStep(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{
		Size: 10, AvailabilityZone: testZone, Tags: map[string]string{driver.GCPDiskNameTag: "d1", driver.GCPZoneTag: testZone},
	})
	if err != nil {
		t.Fatal(err)
	}

	id := newVM(t, m, &driver.GCPNewInstance{Name: "vm", Disks: []driver.GCPAttachedDisk{
		{DeviceName: "data", Source: "zones/" + testZone + "/disks/d1"},
	}})

	if err = m.AttachDiskGCP(ctx, id, vol.ID, "data", false); err != nil {
		t.Fatal(err)
	}

	diskID, err := m.DiskOfDeviceGCP(ctx, id, "data")
	if err != nil || diskID != vol.ID {
		t.Fatalf("DiskOfDeviceGCP = %q, %v, want %q", diskID, err, vol.ID)
	}

	if err = m.SetDiskAutoDeleteGCP(ctx, diskID, id, true); err != nil {
		t.Fatal(err)
	}

	vols, err := m.DescribeVolumes(ctx, []string{vol.ID})
	if err != nil || !vols[0].DeleteOnTermination {
		t.Errorf("volumes = %+v, %v, want the flag on", vols, err)
	}

	inst, err := m.FindInstanceGCP(ctx, "vm", testZone)
	if err != nil || !driver.GCPDisksOf(inst.Tags)[0].AutoDelete {
		t.Errorf("instance = %+v, %v, want the flag on", inst, err)
	}
}

func TestSetDiskAutoDeleteGCP(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img"}, 1)
	if err != nil {
		t.Fatal(err)
	}

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
	if err != nil {
		t.Fatal(err)
	}

	if err := m.SetDiskAutoDeleteGCP(t.Context(), vol.ID, insts[0].ID, true); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("unattached err = %v", err)
	}

	if err := m.AttachDiskGCP(t.Context(), insts[0].ID, vol.ID, "d0", true); err != nil {
		t.Fatal(err)
	}

	if err := m.SetDiskAutoDeleteGCP(t.Context(), vol.ID, insts[0].ID, false); err != nil {
		t.Fatal(err)
	}

	if err := m.SetDiskAutoDeleteGCP(t.Context(), "missing", insts[0].ID, false); !cerrors.IsNotFound(err) {
		t.Fatalf("missing err = %v", err)
	}

	if err := m.RemoveInstance(ctx, insts[0].ID); err != nil {
		t.Fatal(err)
	}

	vols, _ := m.DescribeVolumes(ctx, []string{vol.ID})
	if len(vols) != 1 || vols[0].State != "available" {
		t.Fatalf("autoDelete=false disk should survive delete: %+v", vols)
	}
}

// TestFailedPreconditionReason: a disk in use and a stale fingerprint name the
// reason Compute documents, so the wire answers 400 and 412.
func TestFailedPreconditionReason(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img"}, 2)
	if err != nil {
		t.Fatal(err)
	}

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 10})
	if err != nil {
		t.Fatal(err)
	}

	if err := m.AttachDiskGCP(ctx, insts[0].ID, vol.ID, "d0", false); err != nil {
		t.Fatal(err)
	}

	stale := &driver.GCPInstanceUpdate{Interface: &driver.GCPInterfaceRef{Name: driver.GCPInterfaceName, Fingerprint: "stale"}}

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"attach an attached disk", m.AttachDiskGCP(ctx, insts[1].ID, vol.ID, "d0", false), netdriver.GCPReasonResourceInUse},
		{"delete an attached disk", m.DeleteVolume(ctx, vol.ID), netdriver.GCPReasonResourceInUse},
		{"stale instance", m.UpdateInstanceGCP(ctx, insts[0].ID, stale), netdriver.GCPReasonConditionNotMet},
		{"stale project metadata", m.SetCommonInstanceMetadataGCP(ctx, "p1", "stale", nil), netdriver.GCPReasonConditionNotMet},
	} {
		if !cerrors.IsFailedPrecondition(tt.err) || cerrors.ReasonOf(tt.err) != tt.want {
			t.Errorf("%s: err = %v, reason %q, want %s", tt.name, tt.err, cerrors.ReasonOf(tt.err), tt.want)
		}
	}
}
