package secretsmanager

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// typeInvalidRequest answers more than one error.
const typeInvalidRequest = "InvalidRequestException"

// errorTable holds the Secrets Manager exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "ResourceExistsException"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: "InvalidParameterException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeInvalidRequest},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServiceError"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: typeInvalidRequest},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"DecryptionFailure",
			"EncryptionFailure",
			"InvalidNextTokenException",
			"MalformedPolicyDocumentException",
			"PublicPolicyException",
			"ValidationException",
		},
	})})
}

// writeErr maps canonical cloudemu errors to Secrets Manager JSON error
// responses. Secrets Manager returns errors as HTTP 400 with a "__type" body
// the SDK maps to a typed exception.
func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, secretsdriver.ErrDecryptionFailure):
		// A secret whose KMS key is disabled/pending deletion can't be read;
		// real Secrets Manager answers the dedicated DecryptionFailure
		// exception, not the one of the shared table.
		awsjson.WriteCErr(w, errorTable(), cerrors.NewReason(cerrors.InvalidArgument, "DecryptionFailure", msgDecryptionFailure))
	case errors.Is(err, secretsdriver.ErrEncryptionFailure):
		awsjson.WriteCErr(w, errorTable(), cerrors.NewReason(cerrors.InvalidArgument, "EncryptionFailure", msgEncryptionFailure))
	default:
		awsjson.WriteCErr(w, errorTable(), err)
	}
}
