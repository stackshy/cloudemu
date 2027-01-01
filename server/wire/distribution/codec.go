package distribution

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Codec writes the errors of one registry.
type Codec struct {
	Errors wire.Table[Entry]
	// Challenge is the WWW-Authenticate header of a 401, which tells docker how
	// to log in to the host of r.
	Challenge func(r *http.Request) string
}

// WriteError writes err as the registry answers it, with the challenge when
// the caller has to authenticate.
func (c Codec) WriteError(w http.ResponseWriter, r *http.Request, err error) {
	if c.Challenge != nil && cerrors.GetCode(err) == cerrors.Unauthenticated {
		w.Header().Set("WWW-Authenticate", c.Challenge(r))
	}

	WriteCErr(w, c.Errors, err)
}

// WriteNotImplemented answers an endpoint cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	c.WriteError(w, r, wire.NotImplementedError(r))
}
