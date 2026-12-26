package acr

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/distribution"
)

// registryErrors holds the registry answers that differ from the shared ones.
func registryErrors() wire.Table[distribution.Entry] {
	return distribution.Errors().With(wire.Table[distribution.Entry]{Codes: map[cerrors.Code]distribution.Entry{
		cerrors.InvalidArgument:   {Status: http.StatusBadRequest, Code: "INVALID_REQUEST"},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Code: "INTERNAL"},
		cerrors.ResourceExhausted: {Status: http.StatusTooManyRequests, Code: distribution.CodeTooManyRequests},
		cerrors.Aborted:           {Status: http.StatusConflict, Code: distribution.CodeDenied},
	}})
}

func writeCErr(w http.ResponseWriter, err error) {
	distribution.WriteCErr(w, registryErrors(), err)
}
