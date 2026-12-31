package cloudwatch

import "github.com/stackshy/cloudemu/v2/errors"

// Reasons of the requests CloudWatch refuses, as the API reference names them.
const (
	reasonValidation           = "ValidationError"
	reasonParameterValue       = "InvalidParameterValue"
	reasonParameterCombination = "InvalidParameterCombination"
	reasonParameterInput       = "InvalidParameterInput"
	reasonMissingParameter     = "MissingParameter"
	reasonLimitExceeded        = "LimitExceededException"
	reasonInvalidFormat        = "InvalidFormat"
)

// refuse is the error of a request that breaks a rule.
func refuse(reason, msg string) error { return errors.NewReason(errors.InvalidArgument, reason, msg) }
