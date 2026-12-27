package awsquery

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// Codec writes the errors of one query service. Query and EC2 build it.
type Codec struct {
	errs      wire.Table[Entry]
	namespace string
	ec2       bool
}

// Query is the codec of an awsQuery service with the answers errs, whose
// errors are in the XML namespace of the service.
func Query(namespace string, errs wire.Table[Entry]) Codec {
	return Codec{errs: authAnswers("AccessDenied").With(errs), namespace: namespace}
}

// EC2 is the codec of the ec2Query protocol with the answers errs.
func EC2(errs wire.Table[Entry]) Codec {
	return Codec{errs: authAnswers(codeUnauthorizedOperation).With(errs), ec2: true}
}

// codeUnauthorizedOperation is EC2's IAM denial, and ec2DenyPrefix the start of
// its message.
const (
	codeUnauthorizedOperation = "UnauthorizedOperation"
	ec2DenyPrefix             = "You are not authorized to perform this operation. "
)

// authAnswers holds the codes of a request refused before a service sees it;
// denied is the code of an IAM denial.
// https://docs.aws.amazon.com/IAM/latest/APIReference/CommonErrors.html
func authAnswers(denied string) wire.Table[Entry] {
	reasons := map[string]Entry{
		sigv4.ReasonAccessDenied:     {http.StatusForbidden, denied},
		sigv4.ReasonBadQueryParams:   {http.StatusBadRequest, sigv4.ReasonBadQueryParams},
		sigv4.ReasonBodyHashMismatch: {http.StatusBadRequest, sigv4.ReasonBodyHashMismatch},
		sigv4.ReasonInvalidRegion:    {http.StatusForbidden, sigv4.ReasonBadSignature},
	}

	for _, reason := range []string{
		sigv4.ReasonMissingToken, sigv4.ReasonUnknownKey, sigv4.ReasonBadSignature, sigv4.ReasonIncomplete,
		sigv4.ReasonExpiredToken, sigv4.ReasonRequestExpired, sigv4.ReasonTimeSkewed,
	} {
		reasons[reason] = Entry{http.StatusForbidden, reason}
	}

	return wire.Table[Entry]{Reasons: reasons}
}

// WriteError writes err as the service answers it.
func (c Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	if !c.ec2 {
		WriteQueryCErr(w, c.namespace, c.errs, err)
		return
	}

	e, msg := c.errs.Resolve(err), cerrors.Message(err)
	if e.Code == codeUnauthorizedOperation {
		msg = ec2DenyPrefix + msg
	}

	writeEC2Entry(w, e, msg)
}

// WriteNotImplemented answers an action cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	err := wire.NotImplementedError(r)
	if action := r.FormValue("Action"); action != "" {
		err = cerrors.Newf(cerrors.Unimplemented, "The action %s is not valid for this web service.", action)
	}

	c.WriteError(w, r, err)
}
