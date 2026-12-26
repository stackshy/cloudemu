package cloudwatch

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Request error codes that CloudWatch returns with a 400.
const (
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

// wireError is a request error that carries a real CloudWatch error code and
// HTTP status. Cores return it and both codecs write it as is.
type wireError struct {
	code   string
	msg    string
	status int
	// shape overrides the model error shape the JSON and CBOR codecs send in
	// __type when it differs from the one errorShape derives from code.
	shape string
}

func (e *wireError) Error() string { return e.msg }

// newWireError is a 400 with the given code.
func newWireError(code, msg string) error {
	return &wireError{code: code, msg: msg, status: http.StatusBadRequest}
}

// newNotFoundError is a 404 with the given code.
func newNotFoundError(code, msg string) error {
	return &wireError{code: code, msg: msg, status: http.StatusNotFound}
}

// errDashboardNotFound is the model shape of a missing dashboard on
// GetDashboard and DeleteDashboards. Its query code is ResourceNotFound.
const errDashboardNotFound = "DashboardNotFoundError"

// dashboardNotFound turns a store NotFound into the dashboard's typed 404;
// any other error is returned as is.
func dashboardNotFound(err error) error {
	if !cerrors.IsNotFound(err) {
		return err
	}

	return &wireError{code: errResourceNotFound, shape: errDashboardNotFound, msg: cerrors.Message(err), status: http.StatusNotFound}
}

// asWireError reports whether err is a wireError.
func asWireError(err error) (*wireError, bool) {
	var we *wireError
	if errors.As(err, &we) {
		return we, true
	}

	return nil, false
}
