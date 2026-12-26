package azurestorage

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// The reasons of a caller Azure Storage refuses with a 401. A bad SharedKey
// signature has neither and is a 403 AuthenticationFailed.
// https://learn.microsoft.com/en-us/rest/api/storageservices/common-rest-api-error-codes
const (
	ReasonNoCredentials = "NoAuthenticationInformation"
	ReasonBadToken      = "InvalidAuthenticationInfo"
)

// Codec writes the errors of one storage service. Storage and Table build it.
type Codec struct {
	errs  wire.Table[Entry]
	write func(w http.ResponseWriter, errs wire.Table[Entry], err error)
}

// Storage is the codec of the blob and queue services with the answers errs.
func Storage(errs wire.Table[Entry]) Codec {
	return Codec{errs: authAnswers().With(errs), write: WriteCErr}
}

// Table is the codec of the table service with the answers errs.
func Table(errs wire.Table[Entry]) Codec {
	return Codec{errs: authAnswers().With(errs), write: WriteTableCErr}
}

func authAnswers() wire.Table[Entry] {
	return wire.Table[Entry]{Reasons: map[string]Entry{
		ReasonNoCredentials: {http.StatusUnauthorized, ReasonNoCredentials},
		ReasonBadToken:      {http.StatusUnauthorized, ReasonBadToken},
	}}
}

// WriteError writes err as the service answers it. A 401 carries the challenge
// of Microsoft Entra ID.
func (c Codec) WriteError(w http.ResponseWriter, _ *http.Request, err error) {
	if cerrors.GetCode(err) == cerrors.Unauthenticated && c.errs.Resolve(err).Status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", azurearm.Challenge)
	}

	c.write(w, c.errs, err)
}

// WriteNotImplemented answers an operation cloudemu does not have.
func (c Codec) WriteNotImplemented(w http.ResponseWriter, r *http.Request) {
	c.WriteError(w, r, wire.NotImplementedError(r))
}
