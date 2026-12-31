package emr

import (
	"regexp"
	"slices"
	"strings"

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

// memberName is the Name member as EMR validation errors spell it.
const memberName = "name"

// nullMember is the error for a missing required request member.
func nullMember(member string) error {
	return validationErrorf(
		"1 validation error detected: Value null at '%s' failed to satisfy constraint: Member must not be null", member)
}

// validateEnum rejects a non-empty value outside allowed.
func validateEnum(member, value string, allowed ...string) error {
	if value == "" || slices.Contains(allowed, value) {
		return nil
	}

	return validationErrorf("1 validation error detected: Value '%s' at '%s' failed to satisfy constraint: "+
		"Member must satisfy enum value set: [%s]", value, member, strings.Join(allowed, ", "))
}

// validateRunJobFlow checks the fields RunJobFlow needs before a driver.Cluster is
// created. Name and Instances are required. Name may be empty.
func validateRunJobFlow(in *driver.RunJobFlowInput) error {
	if in.Name == nil {
		return nullMember(memberName)
	}

	if in.Instances == nil {
		return nullMember("instances")
	}

	if err := validateRunJobFlowOptions(in); err != nil {
		return err
	}

	if n := in.Instances.InstanceCount; n != nil && (*n < 1 || *n > maxUniformClusterInstances) {
		return validationErrorf("InstanceCount must be between 1 and %d, got %d.",
			maxUniformClusterInstances, *n)
	}

	return validateNodes(in)
}

// validateNodes checks the instance groups or instance fleets of a RunJobFlow
// request. A cluster uses one or the other.
func validateNodes(in *driver.RunJobFlowInput) error {
	groups, fleets := in.Instances.InstanceGroups, in.Instances.InstanceFleets

	if len(fleets) > 0 {
		if len(groups) > 0 || in.Instances.MasterInstanceType != nil || in.Instances.InstanceCount != nil {
			return validationErrorf("Instance fleets and instance groups are mutually exclusive.")
		}

		return validateFleets(fleets, deref(in.ReleaseLabel))
	}

	if err := validateGroupCounts(groups, 1); err != nil {
		return err
	}

	return validateGroupPolicies(groups)
}

// validateRunJobFlowOptions checks the optional RunJobFlow settings.
func validateRunJobFlowOptions(in *driver.RunJobFlowInput) error {
	if err := validateAutoTermination(in.AutoTerminationPolicy); err != nil {
		return err
	}

	if err := validateEnum("scaleDownBehavior", in.ScaleDownBehavior,
		"TERMINATE_AT_INSTANCE_HOUR", "TERMINATE_AT_TASK_COMPLETION"); err != nil {
		return err
	}

	if err := validateEnum("repoUpgradeOnBoot", in.RepoUpgradeOnBoot, "SECURITY", "NONE"); err != nil {
		return err
	}

	if in.ManagedScalingPolicy != nil {
		collection := collectionGroup
		if len(in.Instances.InstanceFleets) > 0 {
			collection = collectionFleet
		}

		if err := validateManagedScaling(in.ManagedScalingPolicy, deref(in.ReleaseLabel), collection); err != nil {
			return err
		}
	}

	return validateReleaseAndSteps(in)
}

// validateReleaseAndSteps checks the release label, the step concurrency
// and the steps, whose rules depend on it.
func validateReleaseAndSteps(in *driver.RunJobFlowInput) error {
	if in.ReleaseLabel != nil && !releaseLabelPattern.MatchString(*in.ReleaseLabel) {
		return validationErrorf("The supplied release label is invalid: %s.", *in.ReleaseLabel)
	}

	if err := validateStepConcurrency(in.StepConcurrencyLevel); err != nil {
		return err
	}

	return validateSteps(in.Steps, 0, derefInt32(in.StepConcurrencyLevel))
}

func validateStepConcurrency(n *int32) error {
	if n != nil && (*n < 1 || *n > maxStepConcurrency) {
		return validationErrorf("StepConcurrencyLevel must be between 1 and %d, got %d.", maxStepConcurrency, *n)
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
