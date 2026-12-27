package awscbor

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// Names of a refused caller, as a service table and the gate both use them.
const (
	unknownClient = "UnrecognizedClientException"
	accessDenied  = "AccessDeniedException"
)

// Codec writes the errors of one rpc-v2-cbor service. RPCv2 builds it.
type Codec struct{ errs wire.Table[Entry] }

// RPCv2 is the codec of an rpc-v2-cbor service with the answers errs.
func RPCv2(errs wire.Table[Entry]) Codec {
	badSignature := Entry{http.StatusForbidden, "InvalidSignatureException"}

	return Codec{wire.Table[Entry]{Reasons: map[string]Entry{
		sigv4.ReasonMissingToken:   {http.StatusForbidden, "MissingAuthenticationTokenException"},
		sigv4.ReasonUnknownKey:     {http.StatusForbidden, unknownClient},
		sigv4.ReasonBadSignature:   badSignature,
		sigv4.ReasonIncomplete:     {http.StatusForbidden, "IncompleteSignatureException"},
		sigv4.ReasonExpiredToken:   {http.StatusForbidden, "ExpiredTokenException"},
		sigv4.ReasonRequestExpired: badSignature,
		sigv4.ReasonTimeSkewed:     badSignature,
		sigv4.ReasonInvalidRegion:  badSignature,
		sigv4.ReasonAccessDenied:   {http.StatusForbidden, accessDenied},
	}}.With(errs)}
}

// WriteError writes err as the service answers it.
func (c Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	WriteCErr(w, c.errs, err)
}

// WriteNotImplemented answers an operation cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	c.WriteError(w, r, wire.NotImplementedError(r))
}
