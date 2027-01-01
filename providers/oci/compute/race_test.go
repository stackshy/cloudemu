package compute_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	driver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestConcurrentOperationsDoNotDeadlock exercises the paths that cross stores
// under one lock — a launch writing the instance, its boot volume and its VNIC
// attachment, an attach reading one store before writing another, and a pool
// sync driving launches and terminates. It fails as a hang if an exported
// method ever calls another one that takes the same lock.
func TestConcurrentOperationsDoNotDeadlock(t *testing.T) {
	f := newFixture(t)

	const workers = 8

	var wg sync.WaitGroup

	launch := func() {
		defer wg.Done()

		out, err := f.compute.RunInstances(f.ctx, driver.InstanceConfig{
			ImageID: f.image, InstanceType: shape, SubnetID: f.subnet,
		}, 1)
		if !assert.NoError(t, err) {
			return
		}

		vol, err := f.compute.CreateVolume(f.ctx, driver.VolumeConfig{Size: 50})
		if !assert.NoError(t, err) {
			return
		}

		assert.NoError(t, f.compute.AttachVolume(f.ctx, vol.ID, out[0].ID, ""))
		assert.NoError(t, f.compute.DetachVolume(f.ctx, vol.ID, "", ""))
		assert.NoError(t, f.compute.SetTags(out[0].ID, map[string]string{"role": "worker"}))
		assert.NoError(t, f.compute.StopInstances(f.ctx, []string{out[0].ID}))
		assert.NoError(t, f.compute.TerminateInstance(f.ctx, out[0].ID, false))
		assert.NoError(t, f.compute.DeleteVolume(f.ctx, vol.ID))
	}

	read := func() {
		defer wg.Done()

		_, err := f.compute.DescribeInstances(f.ctx, nil, nil)
		assert.NoError(t, err)

		_, err = f.compute.DescribeVolumes(f.ctx, nil)
		assert.NoError(t, err)

		_, err = f.compute.ListVolumeAttachments(f.ctx, f.compartment, "", "")
		assert.NoError(t, err)

		_, err = f.compute.ListBootVolumes(f.ctx, f.compartment)
		assert.NoError(t, err)
	}

	wg.Add(2 * workers)

	for range workers {
		go launch()
		go read()
	}

	wg.Wait()
}

// TestConcurrentPoolScalingDoesNotDeadlock drives the instance pool paths,
// which launch and terminate instances while holding no lock of their own.
func TestConcurrentPoolScalingDoesNotDeadlock(t *testing.T) {
	f := newFixture(t)

	cfg, err := f.compute.CreateInstanceConfiguration(f.ctx, "pool-tpl", driver.OCILaunchSpec{
		Shape: shape, ImageID: f.image, SubnetID: f.subnet,
	}, nil)
	require.NoError(t, err)

	pool, err := f.compute.CreateInstancePool(f.ctx, "pool", cfg.ID, 1, nil, nil)
	require.NoError(t, err)

	var wg sync.WaitGroup

	wg.Add(6) //nolint:mnd // three resizers and three readers

	for _, size := range []int{2, 3, 1} {
		go func() {
			defer wg.Done()

			_, err := f.compute.UpdateInstancePool(f.ctx, pool.ID, driver.OCIUpdate{}, size)
			assert.NoError(t, err)
		}()

		go func() {
			defer wg.Done()

			_, err := f.compute.ListInstancePoolInstances(f.ctx, pool.ID)
			assert.NoError(t, err)
		}()
	}

	wg.Wait()

	require.NoError(t, f.compute.TerminateInstancePool(f.ctx, pool.ID))
}

// TestReturnedValuesAreCopies changes what the reads returned: the stored
// resource must read back as it was.
func TestReturnedValuesAreCopies(t *testing.T) {
	f := newFixture(t)
	tags := map[string]string{"env": "prod"}

	bv, err := f.compute.CreateBootVolume(f.ctx, driver.OCIBootVolume{
		DisplayName: "boot", Tags: tags, SourceDetails: driver.OCISourceDetails{SourceType: "image", ID: f.image},
	})
	require.NoError(t, err)

	bv.Tags["env"] = "changed"

	read, err := f.compute.GetBootVolume(f.ctx, bv.ID)
	require.NoError(t, err)
	assert.Equal(t, tags, read.Tags)

	read.Tags["env"] = "changed"

	list, err := f.compute.ListBootVolumes(f.ctx, f.compartment)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, tags, list[0].Tags)

	list[0].Tags["env"] = "changed"

	group, err := f.compute.CreateVolumeGroup(f.ctx, driver.OCIVolumeGroup{VolumeIDs: []string{bv.ID}, Tags: tags})
	require.NoError(t, err)

	group.VolumeIDs[0], group.Tags["env"] = "changed", "changed"

	group, err = f.compute.GetVolumeGroup(f.ctx, group.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{bv.ID}, group.VolumeIDs)
	assert.Equal(t, tags, group.Tags)

	inst := f.launch(t)

	details, ok := f.compute.InstanceDetails(inst.ID)
	require.True(t, ok)

	details.Metadata = map[string]string{"ssh_authorized_keys": "key"}
	details.ExtendedMetadata = map[string]any{"list": []any{"a"}}
	require.NoError(t, f.compute.SetInstanceDetails(inst.ID, details))

	details.Metadata["ssh_authorized_keys"] = "changed"
	details.ExtendedMetadata["list"].([]any)[0] = "changed" //nolint:errcheck // the test set it

	details, _ = f.compute.InstanceDetails(inst.ID)
	assert.Equal(t, map[string]string{"ssh_authorized_keys": "key"}, details.Metadata)
	assert.Equal(t, map[string]any{"list": []any{"a"}}, details.ExtendedMetadata)
}
