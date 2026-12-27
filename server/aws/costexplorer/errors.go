package costexplorer

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

const (
	codeDataUnavailable  = "DataUnavailableException"
	codeInvalidNextToken = "InvalidNextTokenException"
	codeUnknownOperation = "UnknownOperationException"
)

// errorTable holds the Cost Explorer answers. An error that is not a bad
// request answers InternalFailure.
// https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/CommonErrors.html
func errorTable() wire.Table[awsjson.Entry] {
	return wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.InvalidArgument: {Status: http.StatusBadRequest, Type: "ValidationException"},
		cerrors.Internal:        {Status: http.StatusInternalServerError, Type: "InternalFailure"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {codeDataUnavailable, codeInvalidNextToken, codeUnknownOperation},
	})}
}

// writeErr writes err as Cost Explorer answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
