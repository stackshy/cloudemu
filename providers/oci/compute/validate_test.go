package compute_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const testAD = "cloudemu:US-ASHBURN-1-AD-1"

func errOf[T any](_ T, err error) error { return err }

func (f *fixture) spec() driver.OCILaunch {
	return driver.OCILaunch{
		CompartmentID: f.compartment,
		Config:        driver.InstanceConfig{ImageID: f.image, InstanceType: shape, SubnetID: f.subnet},
		Details:       driver.OCIInstanceDetails{AvailabilityDomain: testAD},
	}
}

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	f := newFixture(t)
	m, ctx := f.compute, f.ctx
	// The server stamps the compartment of a request that names none like this.
	unnamed := scope.WithNamedCompartment(ctx, "")
	inst := f.launch(t)

	launch := func(change func(*driver.OCILaunch)) error {
		spec := f.spec()
		change(&spec)

		return errOf(m.LaunchOCIInstance(ctx, spec))
	}
	sized := func(name string, ocpus, memory float32) error {
		return launch(func(s *driver.OCILaunch) {
			s.Config.InstanceType = name
			s.Details.ShapeConfig = &driver.OCIShapeConfig{OCPUs: ocpus, MemoryInGBs: memory}
		})
	}
	configuration := driver.OCIInstanceConfigurationSpec{CompartmentID: "c"}

	const noCompartment = "compartmentId is required"

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"launch without a compartment", launch(func(s *driver.OCILaunch) { s.CompartmentID = "" }), noCompartment},
		{"launch without a shape", launch(func(s *driver.OCILaunch) { s.Config.InstanceType = "" }), "shape is required"},
		{"launch without a domain", launch(func(s *driver.OCILaunch) { s.Details.AvailabilityDomain = "" }), "availabilityDomain is required"},
		{"launch without a subnet", launch(func(s *driver.OCILaunch) { s.Config.SubnetID = "" }), "createVnicDetails.subnetId is required"},
		{"launch without an image", launch(func(s *driver.OCILaunch) { s.Config.ImageID = "" }), "imageId or sourceDetails is required"},
		{"too many OCPUs", sized(shape, 1000, 0), "shapeConfig.ocpus 1000 is outside"},
		{"too much memory", sized(shape, 1, 100000), "shapeConfig.memoryInGBs 100000 is outside"},
		{"size for a fixed shape", sized("VM.Standard2.1", 1, 0), "shapeConfig is only valid for a flexible shape; VM.Standard2.1 is fixed"},
		{"update to too many OCPUs", errOf(m.UpdateOCIInstance(ctx, inst.ID, driver.OCIInstanceUpdate{
			ShapeConfig: &driver.OCIShapeConfig{OCPUs: 1000},
		})), "shapeConfig.ocpus 1000 is outside"},
		{"unknown sort key", errOf(m.FindOCIInstances(ctx, driver.OCIInstanceFilter{SortBy: "SHAPE"})),
			"sortBy must be TIMECREATED or DISPLAYNAME"},
		{"unknown sort order", errOf(m.FindOCIInstances(ctx, driver.OCIInstanceFilter{SortOrder: "UP"})), "sortOrder must be ASC or DESC"},
		{"image without a compartment", errOf(m.CreateImage(unnamed, driver.ImageConfig{InstanceID: inst.ID})), noCompartment},
		{"volume without a compartment", errOf(m.CreateVolumeFrom(unnamed, driver.VolumeConfig{}, driver.OCISourceDetails{})), noCompartment},
		{"volume group without a compartment", errOf(m.CreateVolumeGroup(unnamed, driver.OCIVolumeGroup{})), noCompartment},
		{"boot volume without a compartment", errOf(m.CreateBootVolume(unnamed, driver.OCIBootVolume{})), noCompartment},
		{"boot volume without a source", errOf(m.CreateBootVolume(ctx, driver.OCIBootVolume{})),
			"sourceDetails is required: a boot volume is cloned from one or restored from a backup"},
		{"backup of no volume", errOf(m.CreateVolumeBackup(ctx, "", "", "", false, nil)), "volumeId is required"},
		{"backup of no boot volume", errOf(m.CreateVolumeBackup(ctx, "", "", "", true, nil)), "bootVolumeId is required"},
		{"attach no volume", errOf(m.AttachVolumeToInstance(ctx, driver.OCIVolumeAttachment{InstanceID: inst.ID})),
			"instanceId and volumeId are required"},
		{"attach no boot volume", errOf(m.AttachBootVolume(ctx, inst.ID, "", "")), "instanceId and bootVolumeId are required"},
		{"VNIC in no subnet", errOf(m.AttachVNIC(ctx, inst.ID, "", "", "", nil)), "instanceId and createVnicDetails.subnetId are required"},
		{"configuration without a compartment", errOf(m.SaveInstanceConfiguration(ctx, driver.OCIInstanceConfigurationSpec{})), noCompartment},
		{"configuration of nothing", errOf(m.SaveInstanceConfiguration(ctx, configuration)), "instanceDetails.launchDetails is required"},
		{"new launch details", errOf(m.UpdateInstanceConfiguration(ctx, "c", driver.OCIUpdate{ChangesLaunch: true})),
			"instanceDetails cannot be updated; create a new instance configuration"},
		{"pool without a compartment", errOf(m.CreateInstancePool(unnamed, "p", "c", 1, nil, nil)), noCompartment},
		{"pool without a configuration", errOf(m.CreateInstancePool(ctx, "p", "", 1, nil, nil)), "instanceConfigurationId is required"},
		{"move to nowhere", m.MoveOCIResource(ctx, "instance", inst.ID, ""), noCompartment},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Contains(t, cerrors.Message(tt.err), tt.want)
		})
	}

	configuration.Launch = &driver.OCILaunchSpec{Shape: shape}
	configuration.InstanceType = "other"
	err := errOf(m.SaveInstanceConfiguration(ctx, configuration))
	assert.Equal(t, cerrors.Unimplemented, cerrors.GetCode(err))
	assert.Equal(t, "instance configuration type other is not emulated; use compute", cerrors.Message(err))
}

func TestUnknownResources(t *testing.T) {
	f := newFixture(t)
	m, ctx := f.compute, f.ctx
	inst := f.launch(t)

	details, _ := m.InstanceDetails(inst.ID)
	backup, err := m.CreateVolumeBackup(ctx, details.BootVolumeID, "", "", true, nil)
	require.NoError(t, err)

	for _, tt := range []struct {
		err  error
		want string
	}{
		{errOf(m.GetOCIInstance(ctx, "x")), "instance x not found"},
		{errOf(m.UpdateOCIInstance(ctx, "x", driver.OCIInstanceUpdate{})), "instance x not found"},
		{errOf(m.GetOCIVolume(ctx, "x")), "volume x not found"},
		{errOf(m.GetVolumeBackup(ctx, "x", false)), "volume backup x not found"},
		{errOf(m.GetVolumeBackup(ctx, backup.ID, false)), "backup " + backup.ID + " is not a volumeBackups member"},
		{m.MoveOCIResource(ctx, "volume", inst.ID, otherCompartment), "resource " + inst.ID + " not found"},
	} {
		assert.Equal(t, cerrors.NotFound, cerrors.GetCode(tt.err), tt.want)
		assert.Equal(t, tt.want, cerrors.Message(tt.err))
	}

	require.NoError(t, m.MoveOCIResource(ctx, "instance", inst.ID, otherCompartment))
	assert.Equal(t, otherCompartment, m.Scope(inst.ID).Compartment)
}

func TestFindOCIInstances(t *testing.T) {
	f := newFixture(t)
	m, ctx := f.compute, f.ctx

	for _, name := range []string{"b", "a", "c"} {
		spec := f.spec()
		spec.Details.DisplayName = name

		_, err := m.LaunchOCIInstance(ctx, spec)
		require.NoError(t, err)
	}

	names := func(filter driver.OCIInstanceFilter) string {
		filter.CompartmentID = f.compartment

		found, err := m.FindOCIInstances(ctx, filter)
		require.NoError(t, err)

		out := ""

		for i := range found {
			d, _ := m.InstanceDetails(found[i].ID)
			out += d.DisplayName
		}

		return out
	}

	assert.Equal(t, "abc", names(driver.OCIInstanceFilter{SortBy: "DISPLAYNAME"}))
	assert.Equal(t, "cba", names(driver.OCIInstanceFilter{SortBy: "DISPLAYNAME", SortOrder: "DESC"}))
	assert.Equal(t, "a", names(driver.OCIInstanceFilter{DisplayName: "a"}))
	assert.Len(t, names(driver.OCIInstanceFilter{}), 3)

	elsewhere, err := m.FindOCIInstances(ctx, driver.OCIInstanceFilter{CompartmentID: otherCompartment})
	require.NoError(t, err)
	assert.Empty(t, elsewhere)
}
