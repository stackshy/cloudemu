package resourceexplorer2

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// errorTable holds the Resource Explorer exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/resource-explorer/latest/apireference/CommonErrors.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Unauthenticated: {Status: http.StatusUnauthorized, Type: "UnauthorizedException"},
	}})
}

// writeErr writes err as Resource Explorer answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsjson.WriteRESTCErr(w, errorTable(), err)
}
