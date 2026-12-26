package cloudformation

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cfn "github.com/stackshy/cloudemu/v2/services/cloudformation/driver"
)

// errorTable holds the CloudFormation error codes. A missing stack is a
// ValidationError, and an error that names one of the driver's exceptions is
// reported under that name.
func errorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{
		Codes: map[cerrors.Code]awsquery.Entry{
			cerrors.NotFound:          {Status: http.StatusBadRequest, Code: "ValidationError"},
			cerrors.AlreadyExists:     {Status: http.StatusBadRequest, Code: "AlreadyExistsException"},
			cerrors.ResourceExhausted: {Status: http.StatusBadRequest, Code: "LimitExceededException"},
		},
		Reasons: map[string]awsquery.Entry{
			cfn.ExceptionAlreadyExists:            {Status: http.StatusBadRequest, Code: cfn.ExceptionAlreadyExists},
			cfn.ExceptionChangeSetNotFound:        {Status: http.StatusNotFound, Code: cfn.ExceptionChangeSetNotFound},
			cfn.ExceptionInsufficientCapabilities: {Status: http.StatusBadRequest, Code: cfn.ExceptionInsufficientCapabilities},
			cfn.ExceptionInvalidChangeSetStatus:   {Status: http.StatusBadRequest, Code: cfn.ExceptionInvalidChangeSetStatus},
			cfn.ExceptionLimitExceeded:            {Status: http.StatusBadRequest, Code: cfn.ExceptionLimitExceeded},
			cfn.ExceptionTokenAlreadyExists:       {Status: http.StatusBadRequest, Code: cfn.ExceptionTokenAlreadyExists},
		},
	})
}

// writeErr writes err as CloudFormation answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, Namespace, errorTable(), err)
}
