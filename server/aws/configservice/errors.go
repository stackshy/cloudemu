package configservice

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	cfgdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// errorTable holds the AWS Config exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: cfgdriver.ExResourceInUse},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ResourceConcurrentModificationException"},
	}})
}

// writeErr maps a driver error to the closest Config JSON error type. Errors
// tagged with a specific Config exception (via driver.APIError) take precedence
// via errors.As so distinct exceptions surface as themselves rather than a
// generic code map.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *cfgdriver.APIError
	if errors.As(err, &apiErr) {
		awsjson.WriteError(w, http.StatusBadRequest, apiErr.Exception, cerrors.Message(err))

		return
	}

	awsjson.WriteCErr(w, errorTable(), err)
}
