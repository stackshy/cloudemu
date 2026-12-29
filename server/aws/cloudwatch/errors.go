package cloudwatch

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awscbor"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const codeResourceAlreadyExists = "ResourceAlreadyExists"

// errorTable holds the CloudWatch query codes of the JSON and CBOR protocols.
// CloudWatch is awsQueryCompatible: errorShape gives the type of a code.
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/CommonErrors.html
func errorTable() wire.Table[awscbor.Entry] {
	return awscbor.Errors().With(wire.Table[awscbor.Entry]{Codes: map[cerrors.Code]awscbor.Entry{
		cerrors.NotFound:          {Status: http.StatusNotFound, Type: errResourceNotFound},
		cerrors.AlreadyExists:     {Status: http.StatusBadRequest, Type: codeResourceAlreadyExists},
		cerrors.InvalidArgument:   {Status: http.StatusBadRequest, Type: errInvalidParameterValue},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: errInternal},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Type: codeLimitExceeded},
	}, Reasons: awscbor.Reasons(requestCodes())}).With(wire.Table[awscbor.Entry]{Reasons: map[string]awscbor.Entry{
		errDashboardNotFound: {Status: http.StatusNotFound, Type: errDashboardNotFound},
	}})
}

// requestCodes are the codes of the errors the handler finds itself, by status.
// Every protocol answers them under the same name.
func requestCodes() map[int][]string {
	return map[int][]string{
		http.StatusBadRequest: {
			errInvalidFormat, errInvalidNextToken, errInvalidParameterCombo, errInvalidParameterInput, errInvalidParameterValue,
			errInvalidRequest, errLimitExceeded, errMalformedQuery, errMissingParameter, errSerialization, errUnknownOperation, errValidation,
		},
		http.StatusNotFound: {errResourceNotFoundException},
	}
}

// tagRouteErrorTable holds the codes of the metric stream and tag operations,
// whose missing resource is a ResourceNotFoundException. The code matters: an
// SDK or Terraform delete waiter matches on it.
func tagRouteErrorTable() wire.Table[awscbor.Entry] {
	return errorTable().With(wire.Table[awscbor.Entry]{Codes: map[cerrors.Code]awscbor.Entry{
		cerrors.NotFound: {Status: http.StatusNotFound, Type: errResourceNotFoundException},
	}})
}

// shapeMembers returns the message member of the shapes the CloudWatch model
// spells "Message". A CBOR member name is case-sensitive, so without it the SDK
// drops the text.
func shapeMembers(shape, msg string) map[string]any {
	switch shape {
	case "ConcurrentModificationException", "ConflictException", shapeInternalServiceFault, errLimitExceeded,
		errResourceNotFoundException:
		return map[string]any{"Message": msg}
	default:
		return nil
	}
}

// writeDriverErr writes a driver error on the JSON and CBOR protocols.
func writeDriverErr(w http.ResponseWriter, err error) {
	writeTableErr(w, errorTable(), err)
}

func writeMetricStreamDriverErr(w http.ResponseWriter, err error) {
	writeTableErr(w, tagRouteErrorTable(), err)
}

// writeTableErr writes the answer errs holds for err as an rpc-v2-cbor error, or
// as the awsJson1_0 error when w is the writer of a JSON request. CloudWatch is
// awsQueryCompatible: the SDK picks the typed error from the model shape in
// __type and takes ErrorCode() from the X-Amzn-Query-Error header.
func writeTableErr(w http.ResponseWriter, errs wire.Table[awscbor.Entry], err error) {
	e, msg := errs.Resolve(err), cerrors.Message(err)
	code, shape := e.Type, errorShape(e.Type)

	if shape == errDashboardNotFound {
		code = errResourceNotFound
	}

	if jw, ok := w.(*jsonWriter); ok {
		jw.writeError(e.Status, code, shape, msg)
		return
	}

	w.Header().Set(queryErrorHeader, queryErrorValue(code, e.Status))
	awscbor.WriteErrorFields(w, awscbor.Entry{Status: e.Status, Type: shape}, msg, shapeMembers(shape, msg))
}

// queryErrorTable holds the CloudWatch error codes of the query protocol.
func queryErrorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:        {Status: http.StatusNotFound, Code: errResourceNotFound},
		cerrors.AlreadyExists:   {Status: http.StatusBadRequest, Code: codeResourceAlreadyExists},
		cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: errInvalidParameterValue},
	}, Reasons: awsquery.Reasons(requestCodes())}).With(wire.Table[awsquery.Entry]{Reasons: map[string]awsquery.Entry{
		errDashboardNotFound: {Status: http.StatusNotFound, Code: errResourceNotFound},
	}})
}

// tagRouteQueryErrorTable holds the codes of the metric stream and tag
// operations, whose missing resource is a ResourceNotFoundException.
func tagRouteQueryErrorTable() wire.Table[awsquery.Entry] {
	return queryErrorTable().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound: {Status: http.StatusNotFound, Code: errResourceNotFoundException},
	}})
}

func writeQueryDriverErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, queryNamespace, queryErrorTable(), err)
}

// writeMetricStreamQueryDriverErr is the query-protocol counterpart of
// writeMetricStreamDriverErr.
func writeMetricStreamQueryDriverErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, queryNamespace, tagRouteQueryErrorTable(), err)
}

// writeTagRouteQueryErr is the query-protocol counterpart of writeTagRouteErr:
// a tag call on a driver without tags is an InvalidAction.
func writeTagRouteQueryErr(w http.ResponseWriter, err error) {
	if errors.Is(err, errTaggingUnsupported) {
		writeQueryDriverErr(w, cerrors.New(cerrors.Unimplemented, err.Error()))
		return
	}

	writeMetricStreamQueryDriverErr(w, err)
}

// codecOf returns the codec of the protocol r speaks.
func codecOf(r *http.Request) server.Codec {
	switch _, proto, _ := cloudwatchOp(r); proto {
	case protoQuery:
		return awsquery.Query(queryNamespace, queryErrorTable())
	case protoJSON:
		return awsjson.RPC(awsjson.Errors())
	case protoCBOR:
	}

	return awscbor.RPCv2(errorTable())
}
