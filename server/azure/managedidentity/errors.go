package managedidentity

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// ficPutErrors holds the ARM codes of a rejected federated credential PUT: the
// identity it belongs to is missing, or a property is wrong.
func ficPutErrors() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.NotFound:        {Status: http.StatusNotFound, Code: "ParentResourceNotFound"},
		cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: "BadRequest"},
	}})
}

func writeFICPutErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, ficPutErrors(), err)
}
