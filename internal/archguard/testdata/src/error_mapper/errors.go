package errormapper

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

type entry struct{ status int }

// The Codes of a wire.Table are a service's overrides.
func errorTable() wire.Table[entry] {
	return wire.Table[entry]{Codes: map[cerrors.Code]entry{
		cerrors.NotFound: {http.StatusNotFound},
	}}
}

var besideTheTable = map[cerrors.Code]int{ // want
	cerrors.NotFound: http.StatusNotFound,
}
