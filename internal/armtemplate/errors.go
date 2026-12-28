// Package template evaluates Azure Resource Manager (ARM JSON) deployment
// templates: parameters and defaults, variables, template expressions and
// functions, copy loops, conditions, dependsOn ordering and outputs.
//
// The package is pure: it never performs I/O. A caller supplies the deployment
// scope (subscription, resource group, location) and, optionally, a
// ReferenceReader that resolves reference() against deployed resources.
package armtemplate

import (
	"errors"
	"strings"
)

// Error codes the evaluator reports. They match the codes real ARM returns in
// a deployment's error details.
const (
	// CodeInvalidTemplate is a template that fails validation or evaluation.
	CodeInvalidTemplate = "InvalidTemplate"
	// CodeResourceNotFound is a reference() to a resource that does not exist.
	CodeResourceNotFound = "ResourceNotFound"
)

// Error is a template validation or evaluation failure carrying the ARM error
// code the deployment reports.
type Error struct {
	Code    string
	Message string
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Code + ": " + e.Message }

// quote wraps a value in single quotes for an error message, doubling any
// embedded single quote the way ARM expression literals escape it.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func invalid(msg string) *Error { return &Error{Code: CodeInvalidTemplate, Message: msg} }

// fnError reports a failure inside one template function.
func fnError(fn, msg string) *Error {
	return invalid("Unable to evaluate template language function '" + fn + "': " + msg)
}

// CodeOf returns the ARM code and the message of an error of this package. Any
// other error is an invalid template.
func CodeOf(err error) (code, msg string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Code, e.Message
	}

	return CodeInvalidTemplate, err.Error()
}
