package elasticache

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// errorTable holds the codes of an error without a fault code, such as a request
// that does not parse.
func errorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: codeClusterNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: codeClusterAlreadyExists},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "InvalidParameterValue"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: codeInvalidClusterState},
	}})
}

// writeErr writes err as ElastiCache answers it. A typed fault carries its wire
// code; the message never begins with a code.
func writeErr(w http.ResponseWriter, err error) {
	var f awsFaulter
	if errors.As(err, &f) {
		awsquery.WriteQueryError(w, Namespace, faultStatus(f.AWSFault()), f.AWSFault(), cerrors.Message(err))
		return
	}

	awsquery.WriteQueryCErr(w, Namespace, errorTable(), err)
}
