package azurearm

import (
	"cmp"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// Challenge is the WWW-Authenticate header of a 401 from an Azure API, which
// sends the client to Microsoft Entra ID for a token.
const Challenge = `Bearer authorization_uri="https://login.microsoftonline.com/common"`

// ARM is the codec of the Resource Manager.
var ARM = Codec{write: WriteCErr} //nolint:gochecknoglobals // an immutable codec

// ServiceBusXML is the codec of Service Bus Atom/XML management endpoints.
var ServiceBusXML = Codec{write: WriteServiceBusXMLCErr} //nolint:gochecknoglobals // an immutable codec

// Codec writes the errors of an Azure API with JSON errors. ARM is the
// Resource Manager's; DataPlane and JSONDataPlane build a data plane's.
type Codec struct {
	write func(w http.ResponseWriter, err error)
	// challenge replaces Challenge, for a service that names its own resource.
	challenge string
}

// WithChallenge returns c with the WWW-Authenticate header challenge.
func (c Codec) WithChallenge(challenge string) Codec {
	c.challenge = challenge

	return c
}

// DataPlane is the codec of a data plane with a nested error body.
func DataPlane(errs wire.Table[DataPlaneEntry]) Codec {
	return Codec{write: func(w http.ResponseWriter, err error) { WriteDataPlaneCErr(w, errs, err) }}
}

// JSONDataPlane is the codec of a data plane with a flat error body.
func JSONDataPlane(errs wire.Table[JSONDataPlaneEntry]) Codec {
	return Codec{write: func(w http.ResponseWriter, err error) { WriteJSONDataPlaneCErr(w, errs, err) }}
}

// WriteError writes err as the API answers it, with the challenge when the
// caller has to authenticate.
func (c Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	if cerrors.GetCode(err) == cerrors.Unauthenticated {
		w.Header().Set("WWW-Authenticate", cmp.Or(c.challenge, Challenge))
	}

	c.write(w, err)
}

// WriteNotImplemented answers an operation cloudemu does not have. An extension
// resource, which only the Resource Manager has, is named by its type.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	if rp, ok := ParsePath(r.URL.Path); ok && rp.IsExtension() {
		WriteExtensionNotImplemented(w, &rp)
		return
	}

	c.WriteError(w, r, wire.NotImplementedError(r))
}
