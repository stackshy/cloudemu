// Package errors provides canonical error codes for cloudemu services.
package errors

import (
	"errors"
	"fmt"
)

// Code represents a canonical error code.
type Code int

const (
	OK Code = iota
	NotFound
	AlreadyExists
	InvalidArgument
	FailedPrecondition
	PermissionDenied
	Throttled
	Internal
	Unimplemented
	ResourceExhausted
	Unavailable
	// Unauthenticated means the credentials are missing, malformed, unknown or expired.
	Unauthenticated
	// Aborted means a concurrency conflict, such as an etag or If-Match mismatch.
	Aborted
)

// codeNames returns the mapping of error codes to their string names.
func codeNames() map[Code]string {
	return map[Code]string{
		OK:                 "OK",
		NotFound:           "NotFound",
		AlreadyExists:      "AlreadyExists",
		InvalidArgument:    "InvalidArgument",
		FailedPrecondition: "FailedPrecondition",
		PermissionDenied:   "PermissionDenied",
		Throttled:          "Throttled",
		Internal:           "Internal",
		Unimplemented:      "Unimplemented",
		ResourceExhausted:  "ResourceExhausted",
		Unavailable:        "Unavailable",
		Unauthenticated:    "Unauthenticated",
		Aborted:            "Aborted",
	}
}

// Codes returns every code except OK, in declaration order. Codecs use it to
// prove that their error tables cover every code.
func Codes() []Code {
	names := codeNames()
	codes := make([]Code, 0, len(names)-1)

	for c := OK + 1; ; c++ {
		if _, ok := names[c]; !ok {
			return codes
		}

		codes = append(codes, c)
	}
}

// String returns the string representation of the error code.
func (c Code) String() string {
	if s, ok := codeNames()[c]; ok {
		return s
	}

	return fmt.Sprintf("Code(%d)", int(c))
}

// ParseCode returns the code whose String is name, such as "Throttled". OK is
// not an error, so it is not found.
func ParseCode(name string) (Code, bool) {
	for _, c := range Codes() {
		if c.String() == name {
			return c, true
		}
	}

	return OK, false
}

// Error is a cloudemu error with a code and message.
//
// Reason is the service's documented name for the failure (for example
// LeaseIdMismatchWithLeaseOperation), never an HTTP status. Details holds
// structured domain data, a plain struct from a driver package and never an
// error. The codec picks the status and the envelope from Code and Reason.
type Error struct {
	Code    Code
	Reason  string
	Message string
	Details any
}

// Error implements the error interface. The reason is left out so the text
// stays the same whether or not a provider names one; read it with ReasonOf.
func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// WithDetails returns a copy of e that carries d. It copies so a shared
// error value is never changed.
func (e *Error) WithDetails(d any) *Error {
	c := *e
	c.Details = d

	return &c
}

// Is reports whether target names the same documented reason, so a sentinel
// error matches its copy that carries details.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error) //nolint:errorlint // errors.Is walks the chain and calls Is on each error of it

	return ok && t.Reason != "" && t.Reason == e.Reason && t.Code == e.Code
}

// New creates a new Error with the given code and message.
func New(code Code, msg string) *Error {
	return &Error{Code: code, Message: msg}
}

// Newf creates a new Error with the given code and formatted message.
func Newf(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// NewReason creates a new Error with the given code, documented reason and message.
func NewReason(code Code, reason, msg string) *Error {
	return &Error{Code: code, Reason: reason, Message: msg}
}

// NewReasonf creates a new Error with the given code, documented reason and formatted message.
func NewReasonf(code Code, reason, format string, args ...any) *Error {
	return &Error{Code: code, Reason: reason, Message: fmt.Sprintf(format, args...)}
}

// WithDetail returns an Error with the code, reason and message of err that
// carries d.
func WithDetail(err error, d any) *Error {
	return &Error{Code: GetCode(err), Reason: ReasonOf(err), Message: Message(err), Details: d}
}

// Message returns the human-readable message of a cloudemu error, without the
// canonical code prefix that Error() prepends. Wire handlers use this so the
// error surfaced to an SDK carries only the human message (real AWS never
// leaks an internal error-taxonomy name into its <Message>/message field).
// For a nil error it returns "", and for a non-cloudemu error it falls back to
// err.Error().
func Message(err error) string {
	if err == nil {
		return ""
	}

	var e *Error
	if errors.As(err, &e) {
		return e.Message
	}

	return err.Error()
}

// GetCode extracts the error code from an error. Returns Internal for non-cloudemu errors
// and OK for nil errors.
func GetCode(err error) Code {
	if err == nil {
		return OK
	}

	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}

	return Internal
}

// ReasonOf returns the documented reason of a cloudemu error, or "" when the
// error is nil, not a cloudemu error, or names no reason.
func ReasonOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}

	return ""
}

// DetailOf returns the details of a cloudemu error when they have type T.
func DetailOf[T any](err error) (T, bool) {
	var (
		e    *Error
		zero T
	)

	if !errors.As(err, &e) {
		return zero, false
	}

	d, ok := e.Details.(T)

	return d, ok
}

// IsNotFound returns true if the error is a NotFound error.
func IsNotFound(err error) bool {
	return GetCode(err) == NotFound
}

// IsAlreadyExists returns true if the error is an AlreadyExists error.
func IsAlreadyExists(err error) bool {
	return GetCode(err) == AlreadyExists
}

// IsThrottled returns true if the error is a Throttled error.
func IsThrottled(err error) bool {
	return GetCode(err) == Throttled
}

// IsInvalidArgument returns true if the error is an InvalidArgument error.
func IsInvalidArgument(err error) bool {
	return GetCode(err) == InvalidArgument
}

// IsFailedPrecondition returns true if the error is a FailedPrecondition error.
func IsFailedPrecondition(err error) bool {
	return GetCode(err) == FailedPrecondition
}

// IsPermissionDenied returns true if the error is a PermissionDenied error.
func IsPermissionDenied(err error) bool {
	return GetCode(err) == PermissionDenied
}
