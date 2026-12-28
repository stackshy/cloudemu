package awsrestxml

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// unknownKey is S3's code for an access key id nobody owns.
const unknownKey = "InvalidAccessKeyId"

// Codec writes the errors of one REST-XML service. S3 and ErrorResponse build
// it.
type Codec struct {
	errs      wire.Table[Entry]
	namespace string
	s3        bool
}

// S3 is the codec of the S3 <Error> document with the answers errs.
// https://docs.aws.amazon.com/AmazonS3/latest/API/ErrorResponses.html
func S3(errs wire.Table[Entry]) Codec {
	denied := Entry{http.StatusForbidden, sigv4.ReasonAccessDenied}
	malformed := Entry{http.StatusBadRequest, "AuthorizationHeaderMalformed"}

	return Codec{s3: true, errs: commonAuthAnswers().With(wire.Table[Entry]{Reasons: map[string]Entry{
		sigv4.ReasonMissingToken:   denied,
		sigv4.ReasonUnknownKey:     {http.StatusForbidden, unknownKey},
		sigv4.ReasonIncomplete:     malformed,
		sigv4.ReasonInvalidRegion:  malformed,
		sigv4.ReasonExpiredToken:   {http.StatusBadRequest, sigv4.ReasonExpiredToken},
		sigv4.ReasonRequestExpired: denied,
	}}).With(errs)}
}

// ErrorResponse is the codec of a service that wraps its error in an
// <ErrorResponse> in its XML namespace, with the answers errs.
func ErrorResponse(namespace string, errs wire.Table[Entry]) Codec {
	return Codec{errs: commonAuthAnswers().With(errs), namespace: namespace}
}

// commonAuthAnswers holds the codes of a request refused before a service sees
// it, named as the common errors of the AWS APIs name them.
func commonAuthAnswers() wire.Table[Entry] {
	reasons := map[string]Entry{
		sigv4.ReasonBadQueryParams:   {http.StatusBadRequest, sigv4.ReasonBadQueryParams},
		sigv4.ReasonBodyHashMismatch: {http.StatusBadRequest, sigv4.ReasonBodyHashMismatch},
		sigv4.ReasonInvalidRegion:    {http.StatusForbidden, sigv4.ReasonBadSignature},
	}

	for _, reason := range []string{
		sigv4.ReasonMissingToken, sigv4.ReasonUnknownKey, sigv4.ReasonBadSignature, sigv4.ReasonIncomplete,
		sigv4.ReasonExpiredToken, sigv4.ReasonRequestExpired, sigv4.ReasonTimeSkewed, sigv4.ReasonAccessDenied,
	} {
		reasons[reason] = Entry{http.StatusForbidden, reason}
	}

	return wire.Table[Entry]{Reasons: reasons}
}

// WriteError writes err as the service answers it.
func (c Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	if c.s3 {
		WriteS3CErr(w, c.errs, err)
		return
	}

	WriteErrorResponseCErr(w, c.namespace, c.errs, err)
}

// WriteNotImplemented answers an operation cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	c.WriteError(w, r, wire.NotImplementedError(r))
}
