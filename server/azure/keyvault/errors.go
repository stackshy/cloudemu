package keyvault

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// codeThrottled is the code of a request over the vault's limits.
const codeThrottled = "Throttled"

// Codes of a missing object.
const (
	codeCertificateNotFound = "CertificateNotFound"
	codeContactsNotFound    = "ContactsNotFound"
	codeIssuerNotFound      = "CertificateIssuerNotFound"
	codeKeyNotFound         = "KeyNotFound"
	codeObjectNotFound      = "NotFound"
	codeVaultNotFound       = "VaultNotFound"
)

// errorTable holds the Key Vault codes that differ from the shared ones.
// notFound names the missing object, such as SecretNotFound. A name that is
// still soft-deleted is a Conflict with its reason as the inner code.
// https://learn.microsoft.com/en-us/azure/key-vault/general/rest-error-codes
func errorTable(notFound string) wire.Table[azurearm.DataPlaneEntry] {
	shared := azurearm.DataPlaneErrors()

	errs := shared.With(wire.Table[azurearm.DataPlaneEntry]{Codes: map[cerrors.Code]azurearm.DataPlaneEntry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: notFound},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "BadParameter"},
		cerrors.FailedPrecondition: shared.Codes[cerrors.PermissionDenied], // a disabled key
		cerrors.Throttled:          {Status: http.StatusTooManyRequests, Code: codeThrottled},
		cerrors.ResourceExhausted:  {Status: http.StatusTooManyRequests, Code: codeThrottled},
	}})

	errs.Reasons[secretsdriver.AzureReasonDeletedButRecoverable] = azurearm.DataPlaneEntry{
		Status: http.StatusConflict, Code: "Conflict", Inner: secretsdriver.AzureReasonDeletedButRecoverable,
	}
	errs.Reasons[azurearm.ReasonMethodNotAllowed] = azurearm.DataPlaneEntry{Status: http.StatusMethodNotAllowed, Code: "BadRequest"}

	for _, code := range []string{
		codeCertificateNotFound, codeContactsNotFound, codeIssuerNotFound, codeKeyNotFound, codeObjectNotFound, codeVaultNotFound,
	} {
		errs.Reasons[code] = azurearm.DataPlaneEntry{Status: http.StatusNotFound, Code: code}
	}

	return errs
}

// writeCErr writes err as the secret operations answer it.
func writeCErr(w http.ResponseWriter, err error) {
	azurearm.WriteDataPlaneCErr(w, errorTable("SecretNotFound"), err)
}

// writeCertErr writes err as the certificate operations answer it.
func writeCertErr(w http.ResponseWriter, err error) {
	azurearm.WriteDataPlaneCErr(w, errorTable(codeCertificateNotFound), err)
}

// writeConfigErr writes err as the certificate issuer operations answer it.
func writeConfigErr(w http.ResponseWriter, err error) {
	azurearm.WriteDataPlaneCErr(w, errorTable(codeIssuerNotFound), err)
}

// writeKeyErr writes err as the key operations answer it.
func writeKeyErr(w http.ResponseWriter, err error) {
	azurearm.WriteDataPlaneCErr(w, errorTable(codeKeyNotFound), err)
}
