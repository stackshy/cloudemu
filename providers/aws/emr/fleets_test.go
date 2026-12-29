package emr_test

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

func fleet(role string, onDemand, spot int32, types ...driver.InstanceTypeConfig) driver.InstanceFleetConfig {
	if len(types) == 0 {
		types = []driver.InstanceTypeConfig{{InstanceType: ptr("m5.xlarge")}}
	}

	return driver.InstanceFleetConfig{
		InstanceFleetType: role, TargetOnDemandCapacity: &onDemand, TargetSpotCapacity: &spot, InstanceTypeConfigs: types,
	}
}

func launchFleets(t *testing.T, m *emr.Mock, release string, fleets ...driver.InstanceFleetConfig) (*driver.Cluster, error) {
	t.Helper()

	return m.RunJobFlow(t.Context(), &driver.RunJobFlowInput{
		Name: ptr("f"), ReleaseLabel: &release,
		Instances: &driver.JobFlowInstancesConfig{InstanceFleets: fleets, KeepJobFlowAliveWhenNoSteps: ptr(true)},
	})
}

func TestInstanceFleetProvisioning(t *testing.T) {
	m, clock := newMock(t, false)

	c, err := launchFleets(t, m, "emr-6.15.0", fleet("MASTER", 1, 0),
		fleet("CORE", 5, 4, driver.InstanceTypeConfig{InstanceType: ptr("m5.2xlarge"), WeightedCapacity: ptr(int32(2))}))
	if err != nil {
		t.Fatal(err)
	}

	if c.InstanceCollectionType != "INSTANCE_FLEET" || c.MasterPublicDNS == "" {
		t.Errorf("collection %q dns %q", c.InstanceCollectionType, c.MasterPublicDNS)
	}

	fleets, _, err := m.ListInstanceFleets(t.Context(), c.ID, "")
	if err != nil || len(fleets) != 2 {
		t.Fatalf("fleets: %+v, %v", fleets, err)
	}

	core := fleets[1]
	if core.State != "RUNNING" || core.ProvisionedOnDemandCapacity != 6 || core.ProvisionedSpotCapacity != 4 {
		t.Errorf("core: %+v", core)
	}

	insts, _ := m.ListInstances(t.Context(), c.ID, driver.InstanceFilter{FleetType: "CORE"})
	if len(insts) != 5 || insts[0].FleetID != core.ID || insts[0].GroupID != "" {
		t.Errorf("core instances: %d", len(insts))
	}

	seen := map[string]bool{}

	all, _ := m.ListInstances(t.Context(), c.ID, driver.InstanceFilter{})
	for _, i := range all {
		seen[i.PrivateIP] = true
	}

	if len(all) != 6 || len(seen) != 6 {
		t.Errorf("%d instances with %d addresses", len(all), len(seen))
	}

	clock.Advance(time.Minute)

	if got := describe(t, m, c.ID).NormalizedInstanceHours; got != 8+5*16 {
		t.Errorf("hours = %d", got)
	}

	if err := m.ModifyInstanceFleet(t.Context(), c.ID, &driver.InstanceFleetModifyConfig{
		InstanceFleetID: &core.ID, TargetOnDemandCapacity: ptr(int32(2)), TargetSpotCapacity: ptr(int32(8)),
	}); err != nil {
		t.Fatal(err)
	}

	fleets, _, _ = m.ListInstanceFleets(t.Context(), c.ID, "")
	if f := fleets[1]; f.ProvisionedOnDemandCapacity != 2 || f.ProvisionedSpotCapacity != 8 || len(f.Instances) != 5 {
		t.Errorf("after resize: %+v", f)
	}

	if _, id, err := m.AddInstanceFleet(t.Context(), c.ID, ptr(fleet("TASK", 0, 1))); err != nil || id == "" {
		t.Errorf("AddInstanceFleet: %q, %v", id, err)
	}

	if _, _, err := m.AddInstanceFleet(t.Context(), c.ID, ptr(fleet("TASK", 0, 1))); err == nil {
		t.Error("second TASK fleet accepted")
	}

	// The whole fleet state survives a snapshot.
	raw, err := snapshottest.Take(t.Context(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := emr.New(&config.Options{Clock: clock})
	if err := dst.Restore(t.Context(), raw); err != nil {
		t.Fatal(err)
	}

	restored, _, err := dst.ListInstanceFleets(t.Context(), c.ID, "")
	if err != nil || len(restored) != 3 || restored[1].ProvisionedSpotCapacity != 8 {
		t.Errorf("restored fleets: %+v, %v", restored, err)
	}
}

func TestInstanceFleetValidation(t *testing.T) {
	m, _ := newMock(t, false)
	master := fleet("MASTER", 1, 0)
	many := make([]driver.InstanceTypeConfig, 6)

	for i := range many {
		many[i].InstanceType = ptr("m5.xlarge")
	}

	weighted := driver.InstanceTypeConfig{InstanceType: ptr("m5.xlarge"), WeightedCapacity: ptr(int32(0))}
	untyped := fleet("CORE", 1, 0)
	untyped.InstanceTypeConfigs = nil

	for name, fleets := range map[string][]driver.InstanceFleetConfig{
		"no master":         {fleet("CORE", 1, 0)},
		"two masters":       {master, master},
		"master capacity 2": {fleet("MASTER", 2, 0)},
		"master both":       {fleet("MASTER", 1, 1)},
		"no capacity":       {master, fleet("CORE", 0, 0)},
		"negative":          {master, fleet("CORE", -1, 2)},
		"six types":         {master, fleet("CORE", 1, 0, many...)},
		"zero weight":       {master, fleet("CORE", 1, 0, weighted)},
		"no types":          {master, untyped},
		"too large":         {master, fleet("CORE", 2147483647, 2147483647)},
		"bad role":          {master, fleet("WORKER", 1, 0)},
	} {
		if _, err := launchFleets(t, m, "emr-6.15.0", fleets...); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	for _, release := range []string{"emr-4.7.0", "emr-5.0.0", "emr-5.0.3"} {
		if _, err := launchFleets(t, m, release, master); err == nil {
			t.Errorf("fleets accepted on %s", release)
		}
	}

	allocated := fleet("CORE", 1, 0, many...)
	allocated.LaunchSpecifications = &driver.InstanceFleetProvisioningSpecifications{
		OnDemandSpecification: &driver.OnDemandSpecification{AllocationStrategy: "lowest-price"},
	}

	if _, err := launchFleets(t, m, "emr-6.15.0", master, allocated); err != nil {
		t.Errorf("six types with an allocation strategy: %v", err)
	}
}

func TestGroupsAndFleetsDoNotMix(t *testing.T) {
	m, _ := newMock(t, false)

	f, err := launchFleets(t, m, "emr-6.15.0", fleet("MASTER", 1, 0))
	if err != nil {
		t.Fatal(err)
	}

	g := launch(t, m, true)

	if _, err := m.ListInstanceGroups(t.Context(), f.ID); err == nil {
		t.Error("ListInstanceGroups worked on a fleet cluster")
	}

	if _, _, err := m.AddInstanceGroups(t.Context(), f.ID, nil); err == nil {
		t.Error("AddInstanceGroups worked on a fleet cluster")
	}

	if _, _, err := m.ListInstanceFleets(t.Context(), g.ID, ""); err == nil {
		t.Error("ListInstanceFleets worked on a group cluster")
	}

	if _, _, err := m.AddInstanceFleet(t.Context(), g.ID, ptr(fleet("TASK", 1, 0))); err == nil {
		t.Error("AddInstanceFleet worked on a group cluster")
	}

	if err := m.ModifyInstanceFleet(t.Context(), f.ID, &driver.InstanceFleetModifyConfig{InstanceFleetID: ptr("if-NOPE")}); err == nil {
		t.Error("unknown fleet accepted")
	}

	fleets, _, _ := m.ListInstanceFleets(t.Context(), f.ID, "")
	if err := m.ModifyInstanceFleet(t.Context(), f.ID, &driver.InstanceFleetModifyConfig{
		InstanceFleetID: &fleets[0].ID, TargetOnDemandCapacity: ptr(int32(3)),
	}); err == nil {
		t.Error("MASTER fleet resized")
	}

	if after, _, _ := m.ListInstanceFleets(t.Context(), f.ID, ""); after[0].TargetOnDemandCapacity != 1 {
		t.Error("rejected change was stored")
	}
}

func TestReconfigureInstanceGroup(t *testing.T) {
	m, _ := newMock(t, false)
	c := launch(t, m, true)
	groups, _ := m.ListInstanceGroups(t.Context(), c.ID)
	id := &groups[1].ID

	conf := func(k, v string) []driver.Configuration {
		return []driver.Configuration{{Classification: "yarn-site", Properties: map[string]string{k: v}}}
	}

	apply := func(mode string, conf []driver.Configuration) *driver.InstanceGroup {
		t.Helper()

		if err := m.ModifyInstanceGroups(t.Context(), []driver.InstanceGroupModifyInput{
			{InstanceGroupID: id, Configurations: conf, ReconfigurationType: mode},
		}); err != nil {
			t.Fatal(err)
		}

		groups, _ := m.ListInstanceGroups(t.Context(), c.ID)

		return groups[1]
	}

	apply("", conf("a", "1"))

	if g := apply("MERGE", conf("b", "2")); len(g.Configurations) != 1 || len(g.Configurations[0].Properties) != 2 {
		t.Errorf("merge: %+v", g.Configurations)
	}

	g := apply("OVERWRITE", conf("c", "3"))
	if len(g.Configurations[0].Properties) != 1 || g.ConfigurationsVersion != 3 || g.Requested != 2 {
		t.Errorf("overwrite: %+v", g)
	}

	if err := m.ModifyInstanceGroups(t.Context(), []driver.InstanceGroupModifyInput{{InstanceGroupID: id, ReconfigurationType: "X"}}); err == nil {
		t.Error("bad ReconfigurationType accepted")
	}
}
