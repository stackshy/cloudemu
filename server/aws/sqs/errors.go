package sqs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const codeMalformedQueryString = "MalformedQueryString"

// queryErrorTable holds the codes of a query request that never becomes a JSON
// request. The errors of an operation come from the JSON handler.
func queryErrorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{
		Codes:   map[cerrors.Code]awsquery.Entry{cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: "InvalidParameterValue"}},
		Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {codeMalformedQueryString}}),
	})
}

// writeQueryErr writes err as SQS answers it in the query protocol.
func writeQueryErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, queryNamespace, queryErrorTable(), err)
}
