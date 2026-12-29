package resourceexplorer2

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

// errorTable holds the Resource Explorer exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/resource-explorer/latest/apireference/CommonErrors.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Unauthenticated: awsjson.Unauthorized(),
	}})
}

// writeErr writes err as Resource Explorer answers it.
func writeErr(w http.ResponseWriter, err error) {
	// The answer for an ARN of a wrong length has the JSON 1.0 form.
	if cerrors.ReasonOf(err) == driver.ReasonARNLength {
		awsjson.WriteCErr(w, errorTable(), err)
		return
	}

	awsjson.WriteRESTCErr(w, errorTable(), err)
}
