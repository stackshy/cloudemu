package cloudwatch

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// queryErrorTable holds the CloudWatch error codes of the query protocol.
func queryErrorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:        {Status: http.StatusNotFound, Code: errResourceNotFound},
		cerrors.AlreadyExists:   {Status: http.StatusBadRequest, Code: "ResourceAlreadyExists"},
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
