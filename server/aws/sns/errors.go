package sns

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// The codes the publish-batch entries carry too.
const (
	codeNotFound         = "NotFound"
	codeInvalidParameter = "InvalidParameter"
)

// errorTable holds the SNS error codes. The SDK maps NotFound to
// NotFoundException and InvalidParameter to InvalidParameterException.
// https://docs.aws.amazon.com/sns/latest/api/API_Publish.html
func errorTable() wire.Table[awsquery.Entry] {
	base := awsquery.QueryErrors()
	denied := base.Codes[cerrors.PermissionDenied]
	denied.Code = "AuthorizationError"

	return base.With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:         {Status: http.StatusNotFound, Code: codeNotFound},
		cerrors.AlreadyExists:    {Status: http.StatusBadRequest, Code: codeInvalidParameter},
		cerrors.InvalidArgument:  {Status: http.StatusBadRequest, Code: codeInvalidParameter},
		cerrors.PermissionDenied: denied,
		cerrors.Throttled:        {Status: http.StatusTooManyRequests, Code: "Throttled"},
		cerrors.Internal:         {Status: http.StatusInternalServerError, Code: "InternalError"},
	}})
}

// writeErr writes err as SNS answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, Namespace, errorTable(), err)
}
