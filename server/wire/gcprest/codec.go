package gcprest

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// challenge is the WWW-Authenticate header of a 401 from a Google API.
const challenge = `Bearer realm="https://accounts.google.com/"`

// Codec writes the errors of a Google REST API.
type Codec struct{ legacy bool }

// The codecs of the Google REST APIs: OnePlatform for the ones with a
// google.rpc status, LegacyAPI for Compute, Cloud Storage and the other APIs
// older than it (see Legacy).
//
//nolint:gochecknoglobals // immutable codecs
var (
	OnePlatform = Codec{}
	LegacyAPI   = Codec{legacy: true}
)

// WriteError writes err as the API answers it, with the challenge when the
// caller has to authenticate.
func (c Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	if cerrors.GetCode(err) == cerrors.Unauthenticated {
		w.Header().Set("WWW-Authenticate", challenge)
	}

	if c.legacy {
		w = Legacy(w)
	}

	if denied, ok := cerrors.DetailOf[DeniedConsumer](err); ok {
		writeProjectDenied(w, denied, cerrors.Message(err))
		return
	}

	WriteCErr(w, err)
}

// WriteNotImplemented answers a method cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	c.WriteError(w, r, wire.NotImplementedError(r))
}
