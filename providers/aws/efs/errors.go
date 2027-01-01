package efs

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/efs/driver"
)

// notFound builds a kind-tagged NotFound error so the wire layer can emit the
// precise EFS exception (e.g. MountTargetNotFound vs FileSystemNotFound).
func notFound(kind, format string, args ...any) error {
	return errors.Newf(errors.NotFound, format, args...).WithDetails(driver.ErrorDetails{Kind: kind})
}

// conflict builds a kind-tagged AlreadyExists error.
func conflict(kind, format string, args ...any) error {
	return errors.Newf(errors.AlreadyExists, format, args...).WithDetails(driver.ErrorDetails{Kind: kind})
}

// conflictWithID builds a kind-tagged AlreadyExists error that carries the id of
// the existing resource, so the wire layer can surface it (e.g. the existing
// file-system id inside a FileSystemAlreadyExists error for idempotent retries).
func conflictWithID(kind, resourceID, format string, args ...any) error {
	return errors.Newf(errors.AlreadyExists, format, args...).WithDetails(driver.ErrorDetails{Kind: kind, ResourceID: resourceID})
}

// incorrectFSState builds the IncorrectFileSystemLifeCycleState condition: a
// kind-tagged FailedPrecondition the wire layer maps to that 409 exception.
func incorrectFSState(fileSystemID, state string) error {
	return errors.Newf(errors.FailedPrecondition,
		"file system %q is in lifecycle state %q; the operation requires it to be %q",
		fileSystemID, state, driver.StateAvailable).WithDetails(driver.ErrorDetails{Kind: driver.KindFileSystemState})
}

// inUse builds a kind-tagged FailedPrecondition error.
func inUse(kind, format string, args ...any) error {
	return errors.Newf(errors.FailedPrecondition, format, args...).WithDetails(driver.ErrorDetails{Kind: kind})
}

// validation builds the ValidationException condition: an InvalidArgument tagged
// KindValidation so the wire layer emits ValidationException rather than the
// generic BadRequest.
func validation(format string, args ...any) error {
	return errors.Newf(errors.InvalidArgument, format, args...).WithDetails(driver.ErrorDetails{Kind: driver.KindValidation})
}

// conflictErr builds the ConflictException condition: an AlreadyExists tagged
// KindConflict.
func conflictErr(format string, args ...any) error {
	return errors.Newf(errors.AlreadyExists, format, args...).WithDetails(driver.ErrorDetails{Kind: driver.KindConflict})
}
