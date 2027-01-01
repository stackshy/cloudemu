package eventbridge

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// errorTable holds the EventBridge exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "ResourceAlreadyExistsException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: "InvalidStateException"},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"IllegalStatusException",
			"InvalidEventPatternException",
		},
	})})
}

// writeErr maps canonical cloudemu errors to EventBridge JSON error responses.
// EventBridge returns errors as HTTP 400 with a "__type" body the SDK maps to a
// typed exception.
func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ebdriver.ErrInvalidEventPattern):
		awsjson.WriteCErr(w, errorTable(), wire.WithReason(err, "InvalidEventPatternException"))
	case errors.Is(err, ebdriver.ErrIllegalStatus):
		awsjson.WriteCErr(w, errorTable(), wire.WithReason(err, "IllegalStatusException"))
	default:
		awsjson.WriteCErr(w, errorTable(), err)
	}
}
