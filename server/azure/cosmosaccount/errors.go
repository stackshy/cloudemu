package cosmosaccount

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// rbacErrors holds the ARM codes of the Cosmos DB role resources that differ
// from the shared ones.
func rbacErrors() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.NotFound:        {Status: http.StatusNotFound, Code: "NotFound"},
		cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: "BadRequest"},
	}})
}

// writeRBACErr maps provider errors to the Cosmos resource provider's codes.
func writeRBACErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, rbacErrors(), err)
}
