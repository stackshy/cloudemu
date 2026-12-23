package searchengine

import (
	"fmt"
	"net/http"
)

// OpenSearch REST error types the engine returns.
const (
	typeIllegalArgument   = "illegal_argument_exception"
	typeParsing           = "parsing_exception"
	typeMapperParsing     = "mapper_parsing_exception"
	typeQueryShard        = "query_shard_exception"
	typeValidation        = "action_request_validation_exception"
	typeIndexNotFound     = "index_not_found_exception"
	TypeIndexExists       = "resource_already_exists_exception"
	typeInvalidIndexName  = "invalid_index_name_exception"
	typeVersionConflict   = "version_conflict_engine_exception"
	typeDocumentMissing   = "document_missing_exception"
	typeStrictMapping     = "strict_dynamic_mapping_exception"
	typeSearchPhase       = "search_phase_execution_exception"
	typeUnsupported       = "unsupported_operation_exception"
	reasonAllShardsFailed = "all shards failed"
)

// Keys of the REST error object.
const (
	keyType      = "type"
	keyReason    = "reason"
	keyIndex     = "index"
	keyIndexUUID = "index_uuid"
	keyRootCause = "root_cause"
	keyCausedBy  = "caused_by"
)

// Error is a failure in the shape the OpenSearch REST API reports it: an HTTP
// status, an exception type and a reason.
type Error struct {
	Status int
	Type   string
	Reason string
	// Meta holds the extra keys of the error object, such as "index".
	Meta map[string]any
	// Cause is the nested "caused_by" error, when the API reports one.
	Cause *Error
	// Shard marks an error OpenSearch raises on the shards while it runs a
	// search; it is reported inside a search_phase_execution_exception.
	Shard bool
	// shardIndex is the index of a shard error that does not carry it in Meta.
	shardIndex string
}

func (e *Error) Error() string { return e.Type + ": " + e.Reason }

// Object is the error object without the envelope, as bulk items carry it.
func (e *Error) Object() map[string]any {
	out := map[string]any{keyType: e.Type, keyReason: e.Reason}
	for k, v := range e.Meta {
		out[k] = v
	}

	if e.Cause != nil {
		out[keyCausedBy] = e.Cause.Object()
	}

	return out
}

// Body is the complete REST error body.
func (e *Error) Body() map[string]any {
	obj := e.Object()
	root := map[string]any{}

	for k, v := range obj {
		if k != keyCausedBy {
			root[k] = v
		}
	}

	if e.Shard {
		index := e.Meta[keyIndex]
		if e.shardIndex != "" {
			index = e.shardIndex
		}

		obj = map[string]any{
			keyType: typeSearchPhase, keyReason: reasonAllShardsFailed, "phase": "query", "grouped": true,
			"failed_shards": []any{map[string]any{keyShard: 0, keyIndex: index, keyReason: obj}},
		}
	}

	obj[keyRootCause] = []any{root}

	return map[string]any{keyError: obj, keyStatus: e.Status}
}

func badRequest(typ, format string, args ...any) *Error {
	return &Error{Status: http.StatusBadRequest, Type: typ, Reason: fmt.Sprintf(format, args...)}
}

func illegal(format string, args ...any) *Error {
	return badRequest(typeIllegalArgument, format, args...)
}

func parsing(format string, args ...any) *Error {
	return badRequest(typeParsing, format, args...)
}

func mapperParsing(format string, args ...any) *Error {
	return badRequest(typeMapperParsing, format, args...)
}

// Unsupported reports a feature of the real API that the engine does not
// implement. It is a 501 so a caller can tell it from a request OpenSearch
// itself would reject.
func Unsupported(format string, args ...any) *Error {
	return &Error{
		Status: http.StatusNotImplemented, Type: typeUnsupported,
		Reason: "cloudemu does not support " + fmt.Sprintf(format, args...),
	}
}

func indexNotFound(name string) *Error {
	return &Error{
		Status: http.StatusNotFound, Type: typeIndexNotFound, Reason: "no such index [" + name + "]",
		Meta: map[string]any{
			keyIndex: name, keyIndexUUID: uuidUnknown, "resource.id": name, "resource.type": "index_or_alias",
		},
	}
}

// shardError is an error a query hits on one index's shards.
func (x *index) shardError(format string, args ...any) *Error {
	e := badRequest(typeQueryShard, format, args...)
	e.Shard = true
	e.Meta = map[string]any{keyIndex: x.name, keyIndexUUID: x.uuid}

	return e
}
