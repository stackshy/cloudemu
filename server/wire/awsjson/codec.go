package awsjson

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// Codec writes the errors of one JSON service. RPC and REST build it.
type Codec struct {
	errs    wire.Table[Entry]
	write   func(w http.ResponseWriter, errs wire.Table[Entry], err error)
	message string
}

// RPC is the codec of an awsJson1.0 or awsJson1.1 service with the answers
// errs. A refused signature or permission is a 400, as in every JSON-RPC API.
// https://docs.aws.amazon.com/amazondynamodb/latest/APIReference/CommonErrors.html
func RPC(errs wire.Table[Entry]) Codec {
	return Codec{errs: authAnswers(http.StatusBadRequest).With(errs), write: WriteCErr}
}

// REST is the codec of a restJson1 service with the answers errs. A refused
// signature or permission is a 403.
// https://docs.aws.amazon.com/eks/latest/APIReference/CommonErrors.html
func REST(errs wire.Table[Entry]) Codec {
	return Codec{errs: authAnswers(http.StatusForbidden).With(errs), write: WriteRESTCErr}
}

// RESTMessage is REST for an endpoint that answers as WriteRESTMessage does.
func RESTMessage(errs wire.Table[Entry]) Codec {
	return Codec{errs: authAnswers(http.StatusForbidden).With(errs), write: WriteRESTMessage}
}

// WithMessage returns c answering every error with message, for an endpoint
// that does not tell its caller why it refused.
func (c Codec) WithMessage(message string) Codec {
	c.message = message

	return c
}

// authAnswers holds the exceptions of a request refused before a service sees
// it. They are the same in every JSON service.
func authAnswers(status int) wire.Table[Entry] {
	badSignature := Entry{Status: status, Type: "InvalidSignatureException"}

	return wire.Table[Entry]{Reasons: map[string]Entry{
		sigv4.ReasonMissingToken:   {Status: status, Type: "MissingAuthenticationTokenException"},
		sigv4.ReasonUnknownKey:     {Status: status, Type: typeUnrecognizedToken},
		sigv4.ReasonBadSignature:   badSignature,
		sigv4.ReasonIncomplete:     {Status: status, Type: "IncompleteSignatureException"},
		sigv4.ReasonExpiredToken:   {Status: status, Type: "ExpiredTokenException"},
		sigv4.ReasonRequestExpired: badSignature,
		sigv4.ReasonTimeSkewed:     badSignature,
		sigv4.ReasonInvalidRegion:  badSignature,
		sigv4.ReasonAccessDenied:   {Status: status, Type: typeAccessDenied},
	}}
}

// WriteError writes err as the service answers it.
func (c Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	if c.message != "" {
		err = cerrors.NewReason(cerrors.GetCode(err), cerrors.ReasonOf(err), c.message)
	}

	c.write(w, c.errs, err)
}

// WriteNotImplemented answers an operation cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	err := wire.NotImplementedError(r)
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		err = cerrors.Newf(cerrors.Unimplemented, "cloudemu does not implement operation %s.", target)
	}

	c.WriteError(w, r, err)
}
