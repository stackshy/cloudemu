package networkfirewall

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	nfdriver "github.com/stackshy/cloudemu/v2/services/networkfirewall/driver"
)

// typeInvalidRequest answers more than one error.
const typeInvalidRequest = "InvalidRequestException"

// errorTable holds the Network Firewall exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: typeInvalidRequest},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: typeInvalidRequest},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: nfdriver.ExInvalidOperation},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerError"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: nfdriver.ExInvalidToken},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			nfdriver.ExInvalidOperation,
			nfdriver.ExInvalidResourcePolicy,
			nfdriver.ExInvalidToken,
			nfdriver.ExUnsupportedOperation,
		},
	})})
}

// writeErr renders err as the Network Firewall exception it represents: a typed
// driver error carries its exact exception name; everything else maps by code.
func writeErr(w http.ResponseWriter, err error) {
	if ex, ok := nfdriver.ExceptionOf(err); ok {
		err = wire.WithReason(err, ex)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}

// capability returns the optional operation family T the driver implements, or
// writes UnsupportedOperationException and returns false.
func capability[T any](h *Handler, w http.ResponseWriter) (T, bool) {
	c, ok := h.db.(T)
	if !ok {
		awsjson.WriteCErr(w, errorTable(), cerrors.NewReason(cerrors.Unimplemented, nfdriver.ExUnsupportedOperation,
			"the operation is not supported by this Network Firewall implementation"))
	}

	return c, ok
}
