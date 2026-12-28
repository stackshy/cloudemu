package kms

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
)

// Exceptions that answer more than one error.
const (
	excDisabled            = "DisabledException"
	excIncorrectKey        = "IncorrectKeyException"
	excInvalidCiphertext   = "InvalidCiphertextException"
	excInvalidKeyUsage     = "InvalidKeyUsageException"
	excKMSInvalidMac       = "KMSInvalidMacException"
	excKMSInvalidSignature = "KMSInvalidSignatureException"
)

// errorTable holds the KMS exceptions that differ from the shared ones.
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: "NotFoundException"},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: "AlreadyExistsException"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: kmsdriver.ExKMSInvalidState},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "KMSInternalException"},
		cerrors.Aborted:            {Status: http.StatusBadRequest, Type: "ConflictException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			kmsdriver.ExCloudHsmClusterInUse,
			kmsdriver.ExCustomKeyStoreHasCMKs,
			kmsdriver.ExCustomKeyStoreInvalidState,
			kmsdriver.ExCustomKeyStoreNameInUse,
			kmsdriver.ExCustomKeyStoreNotFound,
			kmsdriver.ExExpiredImportToken,
			kmsdriver.ExInvalidArn,
			kmsdriver.ExInvalidImportToken,
			kmsdriver.ExInvalidMarker,
			kmsdriver.ExKMSInvalidState,
			kmsdriver.ExTag,
			kmsdriver.ExUnsupportedOperation,
			kmsdriver.ExXksKeyAlreadyInUse,
			kmsdriver.ExXksProxyURIEndpointInUse,
			kmsdriver.ExXksProxyURIInUse,
			kmsdriver.ExXksProxyVpcEndpointServiceInUse,
			excDisabled,
			excIncorrectKey,
			excInvalidCiphertext,
			excInvalidKeyUsage,
			excKMSInvalidMac,
			excKMSInvalidSignature,
		},
	})})
}

// writeErr maps a driver error to the closest KMS JSON error type. Sentinel
// errors take precedence so distinct crypto/state failures reach the client as
// their real typed exceptions rather than a generic ValidationException.
func writeErr(w http.ResponseWriter, err error) {
	var apiErr *kmsdriver.APIError
	if errors.As(err, &apiErr) {
		awsjson.WriteCErr(w, errorTable(), wire.WithReason(err, apiErr.Exception))

		return
	}

	awsjson.WriteCErr(w, errorTable(), wire.WithReason(err, sentinelException(err)))
}
