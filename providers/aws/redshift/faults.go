package redshift

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// newFault returns an error that answers with the exact Redshift error code
// awsCode, such as "InvalidSubnet".
func newFault(kind cerrors.Code, awsCode, format string, args ...any) error {
	return cerrors.NewReasonf(kind, awsCode, format, args...)
}

func errClusterNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "Redshift cluster %q not found", id)
}
