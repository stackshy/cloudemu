package route53

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsrestxml"
)

const (
	codeInvalidInput       = "InvalidInput"
	codeInvalidChangeBatch = "InvalidChangeBatch"
)

// Reasons that answer InvalidInput with a status of their own.
const (
	reasonMethodNotAllowed   = "MethodNotAllowed"
	reasonTaggingUnsupported = "TaggingUnsupported"
)

// errorTable holds the Route 53 error codes of the zone operations, where a
// missing or duplicate resource is the hosted zone.
// https://docs.aws.amazon.com/Route53/latest/APIReference/CommonErrors.html
func errorTable() wire.Table[awsrestxml.Entry] {
	return awsrestxml.ErrorResponseErrors().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: "NoSuchHostedZone"},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "HostedZoneAlreadyExists"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: codeInvalidInput},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: codeInvalidChangeBatch},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Code: "InternalError"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Code: "LimitsExceeded"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Code: "ConcurrentModification"},
	}, Reasons: map[string]awsrestxml.Entry{
		reasonMethodNotAllowed:   {Status: http.StatusMethodNotAllowed, Code: codeInvalidInput},
		reasonTaggingUnsupported: {Status: http.StatusNotImplemented, Code: codeInvalidInput},
	}}).With(wire.Table[awsrestxml.Entry]{Reasons: awsrestxml.Reasons(map[int][]string{
		http.StatusBadRequest: {"HostedZoneNotEmpty", "InvalidDomainName", "LastVPCAssociation", "PublicZoneVPCAssociation"},
		http.StatusNotFound:   {"VPCAssociationNotFound"},
	})})
}

// changeErrorTable holds the codes of ChangeResourceRecordSets. The zone is
// known to exist here, so a missing or duplicate record is a bad change batch.
func changeErrorTable() wire.Table[awsrestxml.Entry] {
	badBatch := awsrestxml.Entry{Status: http.StatusBadRequest, Code: codeInvalidChangeBatch}

	return errorTable().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.NotFound:      badBatch,
		cerrors.AlreadyExists: badBatch,
	}})
}

// healthCheckErrorTable holds the codes of the health check operations.
func healthCheckErrorTable() wire.Table[awsrestxml.Entry] {
	return errorTable().With(wire.Table[awsrestxml.Entry]{Codes: map[cerrors.Code]awsrestxml.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: "NoSuchHealthCheck"},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: "HealthCheckAlreadyExists"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: "HealthCheckInUse"},
	}})
}

// writeTableErr writes err as errs answers it. InvalidChangeBatch has a document
// of its own.
func writeTableErr(w http.ResponseWriter, errs wire.Table[awsrestxml.Entry], err error) {
	if e := errs.Resolve(err); e.Code == codeInvalidChangeBatch {
		writeInvalidChangeBatch(w, e, cerrors.Message(err))
		return
	}

	awsrestxml.WriteErrorResponseCErr(w, xmlns, errs, err)
}

// invalidDomainNamePrefix marks a zone name the provider rejected. It must
// match the prefix the Route 53 provider puts on that error.
const invalidDomainNamePrefix = "InvalidDomainName: "

// writeErr writes an error of a zone operation (Get/Delete/CreateHostedZone).
func writeErr(w http.ResponseWriter, err error) {
	if rest, ok := strings.CutPrefix(cerrors.Message(err), invalidDomainNamePrefix); ok && cerrors.IsInvalidArgument(err) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidDomainName", rest))
		return
	}

	writeTableErr(w, errorTable(), err)
}

func writeChangeErr(w http.ResponseWriter, err error) {
	writeTableErr(w, changeErrorTable(), err)
}

func writeHealthCheckErr(w http.ResponseWriter, err error) {
	writeTableErr(w, healthCheckErrorTable(), err)
}

// writeInvalidChangeBatch writes the InvalidChangeBatch answer e in the shape real
// Route 53 uses, with the reason in Messages.
func writeInvalidChangeBatch(w http.ResponseWriter, e awsrestxml.Entry, msg string) {
	awsrestxml.WriteErrorBody(w, e, msg, invalidChangeBatchResponse{
		Xmlns:    xmlns,
		Messages: []string{msg},
	})
}
