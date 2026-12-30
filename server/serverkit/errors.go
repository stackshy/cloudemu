package serverkit

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// adminErrors holds the status the admin API answers an error with. Any other
// error is a 500.
func adminErrors() wire.Table[int] {
	return wire.Table[int]{Codes: map[cerrors.Code]int{
		cerrors.NotFound:        http.StatusNotFound,
		cerrors.AlreadyExists:   http.StatusConflict,
		cerrors.InvalidArgument: http.StatusBadRequest,
		cerrors.Internal:        http.StatusInternalServerError,
	}}
}
