package cache

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// childErrors holds the ARM codes of the Redis child resources that differ from
// the shared ones.
func childErrors() wire.Table[azurearm.Entry] {
	return azurearm.Errors().With(wire.Table[azurearm.Entry]{Codes: map[cerrors.Code]azurearm.Entry{
		cerrors.InvalidArgument: {Status: http.StatusBadRequest, Code: "InvalidRequestBody"},
	}})
}

// writeChildErr maps a child failure: a missing child is ResourceNotFound and
// a validation failure is InvalidRequestBody, as real Azure reports them.
func writeChildErr(w http.ResponseWriter, rp *azurearm.ResourcePath, err error) {
	if cerrors.IsNotFound(err) {
		writeChildNotFound(w, rp)
		return
	}

	azurearm.WriteCErrFrom(w, childErrors(), err)
}
