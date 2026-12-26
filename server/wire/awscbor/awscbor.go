// Package awscbor writes the errors of the Smithy RPC v2 CBOR protocol, which
// CloudWatch and Keyspaces speak.
package awscbor

import (
	"maps"
	"net/http"

	"github.com/fxamacker/cbor/v2"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// The headers of every rpc-v2-cbor message.
const (
	ProtocolHeader = "Smithy-Protocol"
	Protocol       = "rpc-v2-cbor"
	ContentType    = "application/cbor"
)

// Entry is how a CBOR service answers one error: the HTTP status and the error
// type.
type Entry struct {
	Status int
	Type   string
}

// Errors holds the answers every rpc-v2-cbor service shares. A service replaces
// the types its own API reference documents.
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/CommonErrors.html
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {http.StatusBadRequest, "ResourceNotFoundException"},
		cerrors.AlreadyExists:      {http.StatusBadRequest, "ResourceAlreadyExistsException"},
		cerrors.InvalidArgument:    {http.StatusBadRequest, "ValidationException"},
		cerrors.FailedPrecondition: {http.StatusBadRequest, "ConflictException"},
		cerrors.PermissionDenied:   {http.StatusForbidden, "AccessDeniedException"},
		cerrors.Throttled:          {http.StatusBadRequest, "ThrottlingException"},
		cerrors.Internal:           {http.StatusInternalServerError, "InternalServerException"},
		cerrors.Unimplemented:      {http.StatusBadRequest, "UnknownOperationException"},
		cerrors.ResourceExhausted:  {http.StatusBadRequest, "LimitExceededException"},
		cerrors.Unavailable:        {http.StatusServiceUnavailable, "ServiceUnavailable"},
		cerrors.Unauthenticated:    {http.StatusForbidden, "UnrecognizedClientException"},
		cerrors.Aborted:            {http.StatusConflict, "ConcurrentModificationException"},
	}}
}

// WriteError writes an rpc-v2-cbor error.
func WriteError(w http.ResponseWriter, status int, errType, message string) {
	WriteErrorFields(w, status, errType, message, nil)
}

// WriteErrorFields writes an rpc-v2-cbor error with the extra members of its
// modelled shape.
func WriteErrorFields(w http.ResponseWriter, status int, errType, message string, extra map[string]any) {
	payload := map[string]any{"__type": errType, "message": message}
	maps.Copy(payload, extra)

	body, _ := cbor.Marshal(payload)

	wire.NoteError(w, errType, message)
	w.Header().Set(ProtocolHeader, Protocol)
	w.Header().Set("Content-Type", ContentType)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// WriteCErr writes the answer errs holds for err.
func WriteCErr(w http.ResponseWriter, errs wire.Table[Entry], err error) {
	e := errs.Resolve(err)
	WriteError(w, e.Status, e.Type, cerrors.Message(err))
}
