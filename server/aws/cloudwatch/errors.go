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
	}})
}

// tagRouteErrorTable holds the codes of the metric stream and tag operations,
// whose missing resource is a ResourceNotFoundException. The code matters: an
// SDK or Terraform delete waiter matches on it.
func tagRouteErrorTable() wire.Table[awscbor.Entry] {
	return errorTable().With(wire.Table[awscbor.Entry]{Codes: map[cerrors.Code]awscbor.Entry{
		cerrors.NotFound: {Status: http.StatusNotFound, Type: errResourceNotFoundException},
	}})
}

// writeCBORError writes an rpc-v2-cbor error response, or the awsJson1_0
// error when w is the writer of a JSON request. code is the query error code;
// the model shape goes in __type.
func writeCBORError(w http.ResponseWriter, status int, code, msg string) {
	writeErrorShape(w, status, code, errorShape(code), msg)
}

// writeErrorShape writes an error with an explicit model shape. CloudWatch is
// awsQueryCompatible: the SDK picks the typed error from the shape in __type
// and takes ErrorCode() from the X-Amzn-Query-Error header.
func writeErrorShape(w http.ResponseWriter, status int, code, shape, msg string) {
	if jw, ok := w.(*jsonWriter); ok {
		jw.writeError(status, code, shape, msg)
		return
	}

	w.Header().Set(queryErrorHeader, queryErrorValue(code, status))
	awscbor.WriteErrorFields(w, status, shape, msg, shapeMembers(shape, msg))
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

// writeTableErr writes a wireError as it is and any other error as errs
// answers it.
func writeTableErr(w http.ResponseWriter, errs wire.Table[awscbor.Entry], err error) {
	if we, ok := asWireError(err); ok {
		shape := we.shape
		if shape == "" {
			shape = errorShape(we.code)
		}

		writeErrorShape(w, we.status, we.code, shape, we.msg)

		return
	}

	e := errs.Resolve(err)
	writeCBORError(w, e.Status, e.Type, cerrors.Message(err))
}

// queryErrorTable holds the CloudWatch error codes of the query protocol.
func queryErrorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:        {Status: http.StatusNotFound, Code: errResourceNotFound},
		cerrors.AlreadyExists:   {Status: http.StatusBadRequest, Code: codeResourceAlreadyExists},
		cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: errInvalidParameterValue},
	}})
}

// tagRouteQueryErrorTable holds the codes of the metric stream and tag
// operations, whose missing resource is a ResourceNotFoundException.
func tagRouteQueryErrorTable() wire.Table[awsquery.Entry] {
	return queryErrorTable().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound: {Status: http.StatusNotFound, Code: errResourceNotFoundException},
	}})
}

func writeQueryError(w http.ResponseWriter, status int, code, msg string) {
	awsquery.WriteQueryError(w, queryNamespace, status, code, msg)
}

func writeQueryDriverErr(w http.ResponseWriter, err error) {
	writeQueryTableErr(w, queryErrorTable(), err)
}

// writeMetricStreamQueryDriverErr is the query-protocol counterpart of
// writeMetricStreamDriverErr.
func writeMetricStreamQueryDriverErr(w http.ResponseWriter, err error) {
	writeQueryTableErr(w, tagRouteQueryErrorTable(), err)
}

// writeTagRouteQueryErr is the query-protocol counterpart of writeTagRouteErr:
// a tag call on a driver without tags is an InvalidAction.
func writeTagRouteQueryErr(w http.ResponseWriter, err error) {
	if errors.Is(err, errTaggingUnsupported) {
		writeQueryError(w, http.StatusBadRequest, "InvalidAction", err.Error())
		return
	}

	writeMetricStreamQueryDriverErr(w, err)
}

// writeQueryTableErr writes a wireError as it is and any other error as errs
// answers it.
func writeQueryTableErr(w http.ResponseWriter, errs wire.Table[awsquery.Entry], err error) {
	if we, ok := asWireError(err); ok {
		writeQueryError(w, we.status, we.code, we.msg)
		return
	}

	awsquery.WriteQueryCErr(w, queryNamespace, errs, err)
}

// codecOf returns the codec of the protocol r speaks.
func codecOf(r *http.Request) server.Codec {
	switch _, proto, _ := cloudwatchOp(r); proto {
	case protoQuery:
		return awsquery.Query(queryNamespace, queryErrorTable())
	case protoJSON:
		return awsjson.RPC(awsjson.Errors())
	default:
		return awscbor.RPCv2(errorTable())
	}
}
