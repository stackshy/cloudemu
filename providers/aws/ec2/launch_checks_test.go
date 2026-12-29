package ec2

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ec2tags"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestLaunchChecks(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	for counts, ok := range map[[2]int]bool{{1, 1}: true, {1, 3}: true, {0, 1}: false, {2, 1}: false} {
		assertError(t, m.CheckInstanceCounts(ctx, counts[0], counts[1]), !ok)
	}

	cfg := driver.InstanceConfig{ImageID: "ami-1", InstanceType: "t2.micro", MinCount: 3}
	_, err := m.RunInstances(ctx, cfg, 2)
	assertError(t, err, true)

	made, err := m.RunInstances(ctx, cfg, 3)
	requireNoError(t, err)
	assertEqual(t, 3, len(made))
}

func TestLaunchTemplateInstanceConfig(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	_, err := m.CreateLaunchTemplate(ctx, driver.LaunchTemplateConfig{Name: "lt", InstanceConfig: driver.InstanceConfig{ImageID: "ami-1"}})
	requireNoError(t, err)

	cfg, err := m.LaunchTemplateInstanceConfig(ctx, "lt", "", "")
	requireNoError(t, err)
	assertEqual(t, "ami-1", cfg.ImageID)
	assertEqual(t, "1", cfg.LaunchTemplateVersion)

	_, err = m.LaunchTemplateInstanceConfig(ctx, "lt", "", "7")
	assertError(t, err, true)
}

func TestDescribeInstanceTypes(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	all, err := m.DescribeInstanceTypes(ctx, nil)
	requireNoError(t, err)
	assertEqual(t, 9, len(all))

	two, err := m.DescribeInstanceTypes(ctx, []string{"m5.large", "t2.micro"})
	requireNoError(t, err)
	assertEqual(t, "m5.large", two[0].Name)
	assertEqual(t, 1024, two[1].MemoryMiB)

	_, err = m.DescribeInstanceTypes(ctx, []string{"x9.huge"})
	assertEqual(t, "InvalidInstanceType", cerrors.ReasonOf(err))
}

func TestTagLimits(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
	made, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "ami-1", InstanceType: "t2.micro"}, 1)
	requireNoError(t, err)

	id, many := made[0].ID, make(map[string]string)
	for i := range ec2tags.MaxPerResource {
		many[strings.Repeat("k", i+1)] = "v"
	}

	requireNoError(t, m.TagResource(ctx, id, many))
	requireNoError(t, m.TagResource(ctx, id, map[string]string{"k": "aws:v"}))
	assertEqual(t, "InvalidTagKey.Malformed", cerrors.ReasonOf(m.TagResource(ctx, id, map[string]string{"aws:x": "v"})))
	assertEqual(t, "TagLimitExceeded", cerrors.ReasonOf(m.TagResource(ctx, id, map[string]string{"new": "v"})))

	got, err := m.ResourceTags(ctx, id)
	requireNoError(t, err)
	assertEqual(t, len(many), len(got))

	// The checks of a whole request give the same answers.
	assertEqual(t, "TagLimitExceeded", cerrors.ReasonOf(m.CheckTagCount(ctx, got, map[string]string{"new": "v"})))
	assertEqual(t, "InvalidTagKey.Malformed", cerrors.ReasonOf(m.CheckUserTags(ctx, map[string]string{"aws:x": "v"})))
}

func TestDescribeFilters(t *testing.T) {
	attached := &driver.VolumeInfo{ID: "vol-1", State: "in-use", Size: 8, AttachedTo: "i-1", DeleteOnTermination: true}

	for _, tc := range []struct {
		resource           any
		name, match, other string
	}{
		{attached, "status", "in-use", "available"},
		{attached, "size", "8", "80"},
		{attached, "attachment.status", "attached", "detached"},
		{attached, "attachment.delete-on-termination", "true", "false"},
		{&driver.SnapshotInfo{State: "completed", Encrypted: true}, "encrypted", "true", "false"},
		{&driver.SnapshotInfo{Tags: map[string]string{"env": "prod"}}, "tag:env", "p*", "dev"},
		{&driver.ImageInfo{Architecture: "arm64"}, "architecture", "arm64", "x86_64"},
	} {
		filter := func(name, value string) []driver.DescribeFilter {
			return []driver.DescribeFilter{{Name: name, Values: []string{value}}}
		}

		requireNoError(t, checkDescribeFilters(tc.resource, filter(tc.name, "")))
		assertError(t, checkDescribeFilters(tc.resource, filter("nope", "")), true)
		assertEqual(t, true, matchDescribeFilters(tc.resource, filter(tc.name, tc.match)))
		assertEqual(t, false, matchDescribeFilters(tc.resource, filter(tc.name, tc.other)))
	}

	unattached := []driver.DescribeFilter{{Name: "attachment.delete-on-termination", Values: []string{"false"}}}
	assertEqual(t, false, matchDescribeFilters(&driver.VolumeInfo{}, unattached))
}

// TestFilteredDescribes calls the operations: they narrow the resources and
// refuse a filter their type does not have.
func TestFilteredDescribes(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	for _, size := range []int{8, 9} {
		_, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: size, AvailabilityZone: "us-east-1a"})
		requireNoError(t, err)
	}

	vols, err := m.DescribeVolumesFiltered(ctx, nil, []driver.DescribeFilter{{Name: "size", Values: []string{"9"}}})
	requireNoError(t, err)
	assertEqual(t, 1, len(vols))
	assertEqual(t, 9, vols[0].Size)

	bad := []driver.DescribeFilter{{Name: "nope", Values: []string{"x"}}}

	_, err = m.DescribeVolumesFiltered(ctx, nil, bad)
	assertEqual(t, true, cerrors.IsInvalidArgument(err))
	_, err = m.DescribeSnapshotsFiltered(ctx, nil, bad)
	assertEqual(t, true, cerrors.IsInvalidArgument(err))
	_, err = m.DescribeImagesFiltered(ctx, nil, bad)
	assertEqual(t, true, cerrors.IsInvalidArgument(err))
}
