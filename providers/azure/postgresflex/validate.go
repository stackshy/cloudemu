package postgresflex

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// reasonInvalidParameterValue is the ARM error code of a value outside its enum.
const reasonInvalidParameterValue = "InvalidParameterValue"

// checkHAMode refuses a highAvailability.mode that is not in the enum.
func checkHAMode(mode string) error {
	if rdsdriver.ValidHAMode(mode) {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue, "invalid highAvailability.mode: "+mode)
}

// nameInUse refuses a create whose name a server of another resource group has.
func nameInUse(id string) error {
	return cerrors.NewReason(cerrors.FailedPrecondition, rdsdriver.ReasonServerNameInUse, "server name "+id+" is already in use")
}

// outOfScope answers a request for a server of another resource group.
func outOfScope(id string) error {
	return cerrors.New(cerrors.NotFound, "server "+id+" not found")
}
