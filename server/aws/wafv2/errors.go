package wafv2

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	wafdriver "github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

// errorTable holds the WAF exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: wafdriver.ExNonexistentItem},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: wafdriver.ExDuplicateItem},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: wafdriver.ExInvalidParameter},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: wafdriver.ExOptimisticLock},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "WAFInternalErrorException"},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Type: wafdriver.ExLimitsExceeded},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: wafdriver.ExOptimisticLock},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			wafdriver.ExAssociatedItem,
			wafdriver.ExDuplicateItem,
			wafdriver.ExInvalidParameter,
			wafdriver.ExInvalidPermissionPolicy,
			wafdriver.ExLimitsExceeded,
			wafdriver.ExNonexistentItem,
			wafdriver.ExOptimisticLock,
			wafdriver.ExUnavailableEntity,
		},
	})})
}

// writeErr maps a driver error to the closest WAFv2 JSON error type. Errors
// tagged with a specific WAFv2 exception (via driver.APIError) take precedence
// so distinct exceptions surface as themselves rather than a generic code map.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *wafdriver.APIError
	if errors.As(err, &apiErr) {
		err = wire.WithReason(err, apiErr.Exception)
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
