package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// The reasons ARM refuses a write to a resource group with.
const (
	// ReasonBeingDeleted is for a write to a group, or into one, whose delete is
	// running.
	ReasonBeingDeleted = "ResourceGroupBeingDeleted"
	// ReasonInvalidLocation is for a group that exists in another location.
	ReasonInvalidLocation = "InvalidResourceGroupLocation"
	// ReasonInvalidName is for a name with characters a group cannot have.
	ReasonInvalidName = "InvalidResourceGroupName"
	// ReasonLocationRequired is for a new group without a location.
	ReasonLocationRequired = "LocationRequired"
	// ReasonLocationNotAvailable is for a location that is no Azure region.
	ReasonLocationNotAvailable = "LocationNotAvailableForResourceGroup"
	// ReasonBeingMoved is for a write to a group, or into one, that a move uses.
	ReasonBeingMoved = "ResourcesBeingMoved"
)

// The reasons ARM refuses a move of resources with.
const (
	ReasonInvalidMove      = "InvalidResourceMoveRequest"
	ReasonMoveNotSupported = "ResourceMoveNotSupported"
	ReasonMoveValidation   = "ResourceMoveProviderValidationFailed"
	ReasonResourceNotFound = "ResourceNotFound"
	ReasonScopeLocked      = "ScopeLocked"
)

// BeingDeleted is the error of a write into the group name while its delete is
// running.
func BeingDeleted(name string) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, ReasonBeingDeleted,
		"The resource group '%s' is in deprovisioning state and cannot perform this operation.", name)
}

// BeingMoved is the error of a write into the group name while a move takes
// resources out of it or brings some in.
func BeingMoved(name string) error {
	return cerrors.NewReasonf(cerrors.FailedPrecondition, ReasonBeingMoved,
		"The resource group '%s' is being updated and cannot perform this operation.", name)
}
