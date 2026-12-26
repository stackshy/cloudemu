package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// The reasons ARM refuses a write to a resource group with.
const (
	// ReasonBeingDeleted is for a write to a group, or into one, whose delete is
	// running.
	ReasonBeingDeleted = "ResourceGroupBeingDeleted"
	// ReasonInvalidLocation is for a group that exists in another location.
	ReasonInvalidLocation = "InvalidResourceGroupLocation"
)

// BeingDeleted is the error of a write into the group name while its delete is
// running.
func BeingDeleted(name string) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, ReasonBeingDeleted,
		"The resource group '%s' is in deprovisioning state and cannot perform this operation.", name)
}
