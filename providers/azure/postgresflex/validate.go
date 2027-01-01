package postgresflex

import (
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// reasonInvalidParameterValue is the ARM error code of a value outside its enum.
const reasonInvalidParameterValue = "InvalidParameterValue"

// invalidParameter refuses a value of a request.
func invalidParameter(format string, args ...any) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue, fmt.Sprintf(format, args...))
}

// invalidServerName refuses a new server whose name is not a DNS label.
func invalidServerName() error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue, invalidNameMessage)
}

// checkHAMode refuses a highAvailability.mode that is not in the enum.
func checkHAMode(mode string) error {
	if rdsdriver.ValidHAMode(mode) {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue, "invalid highAvailability.mode: "+mode)
}

// nameInUse refuses a create whose name a server of another resource group has.
func nameInUse(id string) error {
	return cerrors.NewReason(cerrors.FailedPrecondition, rdsdriver.ReasonServerNameAlreadyExists, "Specified server name is already used.")
}

// outOfScope answers a request for a server of another resource group.
func outOfScope(id string) error {
	return cerrors.New(cerrors.NotFound, "server "+id+" not found")
}
