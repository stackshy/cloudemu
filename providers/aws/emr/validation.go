package emr

import (
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

const (
	// maxStepConcurrency is the highest StepConcurrencyLevel EMR allows.
	maxStepConcurrency = 256

	// maxInstancesPerGroup is the documented EMR regional service quota for active
	// instances per instance group (https://docs.aws.amazon.com/general/latest/gr/emr.html).
	maxInstancesPerGroup = 2000

	// maxUniformClusterInstances bounds uniform JobFlowInstancesConfig.InstanceCount:
	// 1 MASTER instance plus up to maxInstancesPerGroup CORE instances.
	maxUniformClusterInstances = maxInstancesPerGroup + 1
)

// releaseLabelPattern is the shape of an EMR release label, e.g. emr-6.15.0.
var releaseLabelPattern = regexp.MustCompile(`^emr-\d+\.\d+\.\d+$`)

func validationErrorf(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ExValidation, format, args...)
}

// validateRunJobFlow checks the fields RunJobFlow needs before a driver.Cluster is
// created. Name and Instances are required. Name may be empty.
func validateRunJobFlow(in *driver.RunJobFlowInput) error {
	if in.Name == nil {
		return validationErrorf("1 validation error detected: Value null at 'name' failed to satisfy constraint: " +
			"Member must not be null")
	}

	if in.Instances == nil {
		return validationErrorf("1 validation error detected: Value null at 'instances' failed to satisfy constraint: " +
			"Member must not be null")
	}

	if err := validateRunJobFlowOptions(in); err != nil {
		return err
	}

	if n := in.Instances.InstanceCount; n != nil && (*n < 1 || *n > maxUniformClusterInstances) {
		return validationErrorf("InstanceCount must be between 1 and %d, got %d.",
			maxUniformClusterInstances, *n)
	}

	return validateGroupCounts(in.Instances.InstanceGroups, 1)
}

// validateRunJobFlowOptions checks the optional RunJobFlow settings.
func validateRunJobFlowOptions(in *driver.RunJobFlowInput) error {
	if err := validateAutoTermination(in.AutoTerminationPolicy); err != nil {
		return err
	}

	if n := in.StepConcurrencyLevel; n != nil && (*n < 1 || *n > maxStepConcurrency) {
		return validationErrorf("StepConcurrencyLevel must be between 1 and %d, got %d.", maxStepConcurrency, *n)
	}

	if in.ReleaseLabel != nil && !releaseLabelPattern.MatchString(*in.ReleaseLabel) {
		return validationErrorf("The supplied release label is invalid: %s.", *in.ReleaseLabel)
	}

	return nil
}

// validateReconfigurationType rejects a type EMR does not know. Empty is
// OVERWRITE.
func validateReconfigurationType(kind string) error {
	switch kind {
	case "", reconfigureMerge, reconfigureOverwrite:
		return nil
	default:
		return validationErrorf("1 validation error detected: Value '%s' at 'instanceGroups.member.reconfigurationType' "+
			"failed to satisfy constraint: Member must satisfy enum value set: [%s, %s]", kind, reconfigureOverwrite, reconfigureMerge)
	}
}

// validateGroupCounts rejects an instance group whose InstanceCount is outside
// [minCount, maxInstancesPerGroup].
func validateGroupCounts(groups []driver.InstanceGroupConfigInput, minCount int32) error {
	for _, g := range groups {
		if g.InstanceCount == nil {
			continue
		}

		if *g.InstanceCount < minCount || *g.InstanceCount > maxInstancesPerGroup {
			return validationErrorf("InstanceCount for instance group %q must be between %d and %d, got %d.",
				deref(g.Name), minCount, maxInstancesPerGroup, *g.InstanceCount)
		}
	}

	return nil
}
