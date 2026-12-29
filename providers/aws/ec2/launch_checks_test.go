package ec2

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestLaunchChecks(t *testing.T) {
	m, ctx := newTestMock(), context.Background()

	for counts, ok := range map[[2]int]bool{{1, 1}: true, {1, 3}: true, {0, 1}: false, {2, 1}: false} {
		assertError(t, m.CheckInstanceCounts(ctx, counts[0], counts[1]), !ok)
	}

	requireNoError(t, m.CheckLaunchSource(ctx, &driver.LaunchSource{MixedInstances: true}))
	assertEqual(t, "ValidationError", cerrors.ReasonOf(m.CheckLaunchSource(ctx, &driver.LaunchSource{})))

	made, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "ami-1", InstanceType: "t2.micro"}, 1)
	requireNoError(t, err)
	requireNoError(t, m.CheckInstanceExists(ctx, made[0].ID))
	assertEqual(t, "InvalidInstanceID.NotFound", cerrors.ReasonOf(m.CheckInstanceExists(ctx, "i-gone")))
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
	many := make(map[string]string)

	for i := range maxUserTagsPerResource {
		many[strings.Repeat("k", i+1)] = "v"
	}

	requireNoError(t, m.CheckUserTags(ctx, many))
	requireNoError(t, m.CheckUserTags(ctx, map[string]string{"k": "aws:v"}))
	requireNoError(t, m.CheckTagCount(ctx, many, map[string]string{"k": "other"}))
	requireNoError(t, m.CheckTagCount(ctx, map[string]string{"aws:x": "v"}, many))
	assertEqual(t, "TagLimitExceeded", cerrors.ReasonOf(m.CheckTagCount(ctx, many, map[string]string{"new": "v"})))

	many["new"] = "v"
	assertEqual(t, "TagLimitExceeded", cerrors.ReasonOf(m.CheckUserTags(ctx, many)))
	assertEqual(t, "InvalidTagKey.Malformed", cerrors.ReasonOf(m.CheckUserTags(ctx, map[string]string{"aws:x": "v"})))
	assertError(t, m.CheckUserTags(ctx, map[string]string{strings.Repeat("é", maxTagKeyLen): strings.Repeat("é", maxTagValueLen)}), false)
	assertError(t, m.CheckUserTags(ctx, map[string]string{strings.Repeat("k", maxTagKeyLen+1): "v"}), true)
	assertError(t, m.CheckUserTags(ctx, map[string]string{"k": strings.Repeat("v", maxTagValueLen+1)}), true)
}

func TestDescribeFilters(t *testing.T) {
	m, ctx := newTestMock(), context.Background()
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

		requireNoError(t, m.CheckDescribeFilters(ctx, tc.resource, filter(tc.name, "")))
		assertError(t, m.CheckDescribeFilters(ctx, tc.resource, filter("nope", "")), true)
		assertEqual(t, true, m.MatchDescribeFilters(ctx, tc.resource, filter(tc.name, tc.match)))
		assertEqual(t, false, m.MatchDescribeFilters(ctx, tc.resource, filter(tc.name, tc.other)))
	}

	unattached := []driver.DescribeFilter{{Name: "attachment.delete-on-termination", Values: []string{"false"}}}
	assertEqual(t, false, m.MatchDescribeFilters(ctx, &driver.VolumeInfo{}, unattached))
}
