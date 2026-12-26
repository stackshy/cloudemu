package cloudformation

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation"
)

// errorTable holds the CloudFormation error codes. A missing stack is a
// ValidationError.
func errorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:          {Status: http.StatusBadRequest, Code: "ValidationError"},
		cerrors.AlreadyExists:     {Status: http.StatusBadRequest, Code: "AlreadyExistsException"},
		cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Code: "LimitExceededException"},
	}})
}

// writeErr writes err as CloudFormation answers it. An error that names its own
// exception, such as InsufficientCapabilitiesException, is reported under that
// name.
func writeErr(w http.ResponseWriter, err error) {
	errs := errorTable()

	var named *cfn.ExceptionError
	if errors.As(err, &named) {
		status := http.StatusBadRequest
		if named.Exception() == cfn.ExceptionChangeSetNotFound {
			status = http.StatusNotFound
		}

		errs = errs.With(wire.Table[awsquery.Entry]{Reasons: awsquery.Reasons(map[int][]string{status: {named.Exception()}})})
		err = cerrors.NewReason(cerrors.GetCode(err), named.Exception(), cerrors.Message(err))
	}

	awsquery.WriteQueryCErr(w, Namespace, errs, err)
}
