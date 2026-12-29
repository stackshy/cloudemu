package ec2

import (
	"context"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

var (
	_ driver.LaunchChecker          = (*Mock)(nil)
	_ driver.LaunchTemplateResolver = (*Mock)(nil)
	_ driver.InstanceChecker        = (*Mock)(nil)
)

// CheckInstanceCounts implements driver.LaunchChecker.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckInstanceCounts(_ context.Context, minCount, maxCount int) error {
	if minCount < 1 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value '%d' for parameter minCount is invalid. minCount must be greater than 0", minCount)
	}

	if maxCount < minCount {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value '%d' for parameter maxCount is invalid. maxCount must be greater than or equal to minCount %d", maxCount, minCount)
	}

	return nil
}

// CheckLaunchSource implements driver.LaunchChecker.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckLaunchSource(_ context.Context, src *driver.LaunchSource) error {
	if *src == (driver.LaunchSource{}) {
		return cerrors.NewReason(cerrors.InvalidArgument, "ValidationError",
			"Valid requests must contain either a LaunchTemplate, LaunchConfigurationName, "+
				"InstanceId or MixedInstancesPolicy parameter.")
	}

	return nil
}

// CheckInstanceExists implements driver.InstanceChecker.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (m *Mock) CheckInstanceExists(ctx context.Context, instanceID string) error {
	if _, err := m.DescribeInstances(ctx, []string{instanceID}, nil); err != nil {
		return cerrors.NewReason(cerrors.NotFound, "InvalidInstanceID.NotFound", "instance "+instanceID+" not found")
	}

	return nil
}

// LaunchTemplateInstanceConfig implements driver.LaunchTemplateResolver. The
// config names the template and the version it came from.
func (m *Mock) LaunchTemplateInstanceConfig(ctx context.Context, name, id, version string) (driver.InstanceConfig, error) {
	version = nonEmpty(version, "$Default")

	versions, err := m.DescribeLaunchTemplateVersions(ctx, driver.DescribeLaunchTemplateVersionsInput{
		Name: name, ID: id, Versions: []string{version},
	})
	if err != nil {
		return driver.InstanceConfig{}, err
	}

	if len(versions) == 0 {
		return driver.InstanceConfig{}, cerrors.Newf(cerrors.NotFound, "launch template version %q not found", version)
	}

	cfg := versions[0].InstanceConfig
	cfg.LaunchTemplateID = versions[0].LaunchTemplateID
	cfg.LaunchTemplateVersion = strconv.Itoa(versions[0].VersionNumber)

	return cfg, nil
}
