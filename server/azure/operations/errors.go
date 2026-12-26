package operations

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const reasonMethodNotAllowed = "MethodNotAllowed"

// errorTable holds the answers of a poll that differ from ARM's shared ones.
func errorTable() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{
		Codes: map[cerrors.Code]azurearm.Entry{
			cerrors.NotFound: {Status: http.StatusNotFound, Code: "NotFound"},
		},
		Reasons: map[string]azurearm.Entry{
			reasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Code: reasonMethodNotAllowed},
		},
	})
}
