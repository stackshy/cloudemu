package driver

import (
	"fmt"
	"maps"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// OpenSearch Service exception names. These select the precise
// X-Amzn-Errortype at the wire layer for exceptions that don't map one-to-one
// to canonical cloudemu codes.
const (
	ExResourceNotFound       = "ResourceNotFoundException"
	ExResourceAlreadyExists  = "ResourceAlreadyExistsException"
	ExValidation             = "ValidationException"
	ExLimitExceeded          = "LimitExceededException"
	ExInternal               = "InternalException"
	ExInvalidPaginationToken = "InvalidPaginationTokenException"
	// ExDependencyFailure is what the index operations return when the domain's
	// cluster cannot serve them.
	ExDependencyFailure = "DependencyFailureException"
)

// OpenSearch error types, the reasons of the errors a domain's cluster answers
// with.
const (
	TypeIllegalArgument  = "illegal_argument_exception"
	TypeIndexExists      = "resource_already_exists_exception"
	TypeResourceNotFound = "resource_not_found_exception"
	TypeUnsupported      = "unsupported_operation_exception"
)

// SearchFailure is the detail of an error a domain's cluster answers with, as
// opposed to one of the service in front of it (cerrors.DetailOf). The code of
// the error is its kind and the reason its OpenSearch error type.
type SearchFailure struct {
	// Meta holds the extra keys of the error object, such as "index".
	Meta map[string]any
	// Cause is the nested "caused_by" error, when the API reports one.
	Cause *SearchFailureCause
	// Shard marks an error the shards of ShardIndex raise while they run a query.
	// The API wraps it in a search_phase_execution_exception.
	Shard      bool
	ShardIndex string
	// Partial marks a shard error of a search that other shards answered.
	Partial bool
}

// SearchFailureCause is the error behind another one.
type SearchFailureCause struct {
	Type, Reason string
}

// NewSearchError returns an error of the OpenSearch error type typ.
func NewSearchError(code cerrors.Code, typ, reason string, f SearchFailure) *cerrors.Error {
	return cerrors.NewReason(code, typ, reason).WithDetails(f)
}

// PartialFailure is the shard error err of a search that other shards answered.
func PartialFailure(err error) error {
	f, _ := cerrors.DetailOf[SearchFailure](err)
	f.Partial = true

	return NewSearchError(cerrors.GetCode(err), cerrors.ReasonOf(err), cerrors.Message(err), f)
}

// Keys of an error object.
const (
	keyType   = "type"
	keyReason = "reason"
)

// ErrorObject is the error object of the REST API for err.
func ErrorObject(err error) map[string]any {
	obj := map[string]any{keyType: cerrors.ReasonOf(err), keyReason: cerrors.Message(err)}
	f, _ := cerrors.DetailOf[SearchFailure](err)
	maps.Copy(obj, f.Meta)

	if f.Cause != nil {
		obj["caused_by"] = map[string]any{keyType: f.Cause.Type, keyReason: f.Cause.Reason}
	}

	return obj
}

// NewShardFailure reports that the shards of index failed with err.
func NewShardFailure(index string, err error) ShardFailure {
	return ShardFailure{Index: index, Reason: ErrorObject(err)}
}

// Unsupported reports a feature of the real REST API that the emulator does not
// implement, so a caller can tell it from a request OpenSearch would reject.
func Unsupported(format string, args ...any) *cerrors.Error {
	return NewSearchError(cerrors.Unimplemented, TypeUnsupported,
		"cloudemu does not support "+fmt.Sprintf(format, args...), SearchFailure{})
}
