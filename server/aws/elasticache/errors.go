package elasticache

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const codeMissingParameter = "MissingParameter"

// errorTable holds the codes of an error without a fault code, such as a request
// that does not parse.
func errorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: codeClusterNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: codeClusterAlreadyExists},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "InvalidParameterValue"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: codeInvalidClusterState},
	}, Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {codeMissingParameter}})})
}

// writeErr writes err as ElastiCache answers it. The reason of a provider error is
// its fault code; the message never begins with a code.
func writeErr(w http.ResponseWriter, err error) {
	errs := errorTable()
	if code := cerrors.ReasonOf(err); code != "" {
		errs = errs.With(wire.Table[awsquery.Entry]{Reasons: awsquery.Reasons(map[int][]string{faultStatus(code): {code}})})
	}

	awsquery.WriteQueryCErr(w, Namespace, errs, err)
}
