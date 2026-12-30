// Package grpcstatus turns cloudemu errors into gRPC statuses.
package grpcstatus

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Entry is how a gRPC API answers one error.
type Entry struct {
	Code codes.Code
}

// Errors holds the answer of every cerrors code.
// https://cloud.google.com/apis/design/errors
func Errors() wire.Table[Entry] {
	return wire.Table[Entry]{Codes: map[cerrors.Code]Entry{
		cerrors.NotFound:           {codes.NotFound},
		cerrors.AlreadyExists:      {codes.AlreadyExists},
		cerrors.InvalidArgument:    {codes.InvalidArgument},
		cerrors.FailedPrecondition: {codes.FailedPrecondition},
		cerrors.PermissionDenied:   {codes.PermissionDenied},
		cerrors.Throttled:          {codes.ResourceExhausted},
		cerrors.Internal:           {codes.Internal},
		cerrors.Unimplemented:      {codes.Unimplemented},
		cerrors.ResourceExhausted:  {codes.ResourceExhausted},
		cerrors.Unavailable:        {codes.Unavailable},
		cerrors.Unauthenticated:    {codes.Unauthenticated},
		cerrors.Aborted:            {codes.Aborted},
	}}
}

// CodeOf returns the cerrors code errs answers with the gRPC code c, the reverse
// of Resolve. The first in the order of cerrors.Codes() wins where two share c, and a
// code no entry has is Internal.
func CodeOf(errs wire.Table[Entry], c codes.Code) cerrors.Code {
	for _, code := range cerrors.Codes() {
		if errs.Codes[code].Code == c {
			return code
		}
	}

	return cerrors.Internal
}

// FromError returns the status error errs holds for err, with cerrors.Message
// as its message. A nil error stays nil.
func FromError(errs wire.Table[Entry], err error) error {
	if err == nil {
		return nil
	}

	return status.Error(errs.Resolve(err).Code, cerrors.Message(err))
}
