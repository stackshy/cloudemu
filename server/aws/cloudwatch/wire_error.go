package cloudwatch

import (
	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Request error codes that CloudWatch returns with a 400.
const (
	errInvalidRequest        = "InvalidRequest"
	errMalformedQuery        = "MalformedQueryString"
	errInvalidFormat         = "InvalidFormat"
	errInvalidNextToken      = "InvalidNextToken"
	errInvalidParameterValue = "InvalidParameterValue"
	errInvalidParameterCombo = "InvalidParameterCombination"
	errLimitExceeded         = "LimitExceededException"
	errMissingParameter      = "MissingParameter"
	errValidation            = "ValidationError"
)

// codeLimitExceeded is the 400 code of an account limit.
const codeLimitExceeded = "LimitExceeded"

// errResourceNotFound is the 404 code of the alarm and dashboard ops.
const errResourceNotFound = "ResourceNotFound"

// errResourceNotFoundException is the 404 code of the anomaly detector ops.
const errResourceNotFoundException = "ResourceNotFoundException"

// newWireError is a request error CloudWatch answers with the given code and a
// 400.
func newWireError(code, msg string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, code, msg)
}

// newNotFoundError is a 404 with the given code.
func newNotFoundError(code, msg string) error { return cerrors.NewReason(cerrors.NotFound, code, msg) }

// errDashboardNotFound is the model shape of a missing dashboard on
// GetDashboard and DeleteDashboards. Its query code is ResourceNotFound.
const errDashboardNotFound = "DashboardNotFoundError"

// dashboardNotFound turns a store NotFound into the dashboard's typed 404;
// any other error is returned as is.
func dashboardNotFound(err error) error {
	if !cerrors.IsNotFound(err) {
		return err
	}

	return newNotFoundError(errDashboardNotFound, cerrors.Message(err))
}
