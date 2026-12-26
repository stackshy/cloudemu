package errormapper

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Outside errors.go a table is a mapper like any other.
func inHandler() wire.Table[int] {
	return wire.Table[int]{Codes: map[cerrors.Code]int{ // want
		cerrors.NotFound: http.StatusNotFound,
	}}
}
