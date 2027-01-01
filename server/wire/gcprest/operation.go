package gcprest

import (
	"encoding/json"
	"path"
	"strings"
	"time"

	"google.golang.org/grpc/codes"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// statusDone is the state of an operation that has finished.
const statusDone = "DONE"

// computeOperationKind is the kind of every compute.Operation.
const computeOperationKind = "compute#operation"

// ResultRenderer renders the typed messages a service's operation carries,
// from the Result and Detail of its record.
type ResultRenderer interface {
	// RenderOperationResult returns the operation's response and metadata as
	// google.protobuf.Any JSON. Either is nil when the operation has none.
	RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error)
}

// LongRunning renders op as a completed google.longrunning.Operation. A
// canceled or failed operation carries an error and no response. The status
// field is not part of that message: GKE's container.Operation reads it
// instead of done, and other clients ignore it.
func LongRunning(op *opdriver.Operation, response, metadata json.RawMessage) map[string]any {
	body := map[string]any{"name": op.Name, "done": true, "status": statusDone}

	if metadata != nil {
		body["metadata"] = metadata
	}

	switch {
	case op.Canceled:
		body["error"] = rpcStatus(codes.Canceled, "Operation was canceled")
	case op.Err != nil:
		body["error"] = rpcStatus(RPCCode(op.Err.Code), op.Err.Message)
	case response != nil:
		body["response"] = response
	}

	return body
}

// rpcStatus is a google.rpc.Status without details.
func rpcStatus(code codes.Code, msg string) map[string]any {
	return map[string]any{"code": code, "message": msg}
}

// ComputeOperation renders op as a compute#operation on host. Name, Parent
// and Target of the record are paths below /compute/v1/, such as
// "projects/p/zones/z/instances/vm1".
func ComputeOperation(op *opdriver.Operation, host string) Operation {
	link := func(p string) string {
		if p == "" {
			return ""
		}

		return strings.TrimSuffix(host, "/") + BasePrefix + p
	}

	out := Operation{
		Kind:          computeOperationKind,
		ID:            idgen.GCPNumericID(op.Name),
		Name:          op.Name[strings.LastIndexByte(op.Name, '/')+1:],
		OperationType: op.Type,
		TargetID:      op.TargetID,
		ClientOpID:    op.RequestID,
		TargetLink:    link(op.Target),
		User:          OperationUser,
		Status:        statusDone,
		Progress:      op.Progress,
		InsertTime:    op.Created.UTC().Format(time.RFC3339Nano),
		StartTime:     op.Started.UTC().Format(time.RFC3339Nano),
		EndTime:       op.Ended.UTC().Format(time.RFC3339Nano),
		SelfLink:      link(op.Name),
	}

	switch path.Base(path.Dir(op.Parent)) {
	case ScopeZones:
		out.Zone = link(op.Parent)
	case ScopeRegions:
		out.Region = link(op.Parent)
	}

	return out
}

// RPCCode is the google.rpc.Code of a CloudEmu error code. A code with no
// counterpart is Internal.
func RPCCode(code cerrors.Code) codes.Code {
	c, ok := map[cerrors.Code]codes.Code{
		cerrors.OK:                 codes.OK,
		cerrors.NotFound:           codes.NotFound,
		cerrors.AlreadyExists:      codes.AlreadyExists,
		cerrors.InvalidArgument:    codes.InvalidArgument,
		cerrors.FailedPrecondition: codes.FailedPrecondition,
		cerrors.PermissionDenied:   codes.PermissionDenied,
		cerrors.Throttled:          codes.ResourceExhausted,
		cerrors.Internal:           codes.Internal,
		cerrors.Unimplemented:      codes.Unimplemented,
		cerrors.ResourceExhausted:  codes.ResourceExhausted,
		cerrors.Unavailable:        codes.Unavailable,
		cerrors.Unauthenticated:    codes.Unauthenticated,
		cerrors.Aborted:            codes.Aborted,
	}[code]
	if !ok {
		return codes.Internal
	}

	return c
}
