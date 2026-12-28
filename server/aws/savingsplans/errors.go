package savingsplans

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// typeValidation answers more than one error.
const typeValidation = "ValidationException"

// errorTable holds the Savings Plans exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: typeValidation},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeValidation},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusNotFound: {
			"ResourceNotFoundException",
		},
		http.StatusInternalServerError: {
			"InternalServerException",
		},
	})})
}

// writeErr answers err as Savings Plans does.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteCErr(w, errorTable(), err)
}
