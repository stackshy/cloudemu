package elasticache

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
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
	}, Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {
		codeMissingParameter, cachedriver.FaultInvalidParameterValue, cachedriver.FaultInvalidParameterCombination,
	}})})
}

// writeErr writes err as ElastiCache answers it. A typed fault carries its wire
// code; the message never begins with a code.
func writeErr(w http.ResponseWriter, err error) {
	errs := errorTable()

	var f awsFaulter
	if errors.As(err, &f) {
		code := f.AWSFault()
		errs = errs.With(wire.Table[awsquery.Entry]{Reasons: awsquery.Reasons(map[int][]string{faultStatus(code): {code}})})
		err = cerrors.NewReason(cerrors.GetCode(err), code, cerrors.Message(err))
	}

	awsquery.WriteQueryCErr(w, Namespace, errs, err)
}
