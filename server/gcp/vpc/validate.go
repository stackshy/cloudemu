package vpc

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// writeInvalidField answers 400 invalid in the wording compute uses for a
// rejected field value.
func writeInvalidField(w http.ResponseWriter, field, value, detail string) {
	msg := "Invalid value for field '" + field + "': '" + value + "'."
	if detail != "" {
		msg += " " + detail
	}

	gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, msg))
}
