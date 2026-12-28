package storageaccount

import (
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
)

// armAccountSasRequest is the AccountSasParameters body of POST
// …/storageAccounts/{name}/ListAccountSas.
// https://learn.microsoft.com/en-us/rest/api/storagerp/storage-accounts/list-account-sas
type armAccountSasRequest struct {
	SignedServices      string `json:"signedServices"`
	SignedResourceTypes string `json:"signedResourceTypes"`
	SignedPermission    string `json:"signedPermission"`
	SignedIP            string `json:"signedIp"`
	SignedProtocol      string `json:"signedProtocol"`
	SignedStart         string `json:"signedStart"`
	SignedExpiry        string `json:"signedExpiry"`
	KeyToSign           string `json:"keyToSign"`
}

// armServiceSasRequest is the ServiceSasParameters body of POST
// …/storageAccounts/{name}/ListServiceSas.
// https://learn.microsoft.com/en-us/rest/api/storagerp/storage-accounts/list-service-sas
type armServiceSasRequest struct {
	CanonicalizedResource string `json:"canonicalizedResource"`
	SignedResource        string `json:"signedResource"`
	SignedPermission      string `json:"signedPermission"`
	SignedIP              string `json:"signedIp"`
	SignedProtocol        string `json:"signedProtocol"`
	SignedStart           string `json:"signedStart"`
	SignedExpiry          string `json:"signedExpiry"`
	SignedIdentifier      string `json:"signedIdentifier"`
	KeyToSign             string `json:"keyToSign"`
}

// listAccountSas serves POST …/ListAccountSas: an account SAS signed with the
// account key, in the string-to-sign layout of
// https://learn.microsoft.com/en-us/rest/api/storageservices/create-account-sas.
func (h *Handler) listAccountSas(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body armAccountSasRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if missing := firstMissing(map[string]string{
		"signedServices": body.SignedServices, "signedResourceTypes": body.SignedResourceTypes,
		"signedPermission": body.SignedPermission, "signedExpiry": body.SignedExpiry,
	}); missing != "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonMissingRequiredParameter,
			"Required parameter "+missing+" is missing (null)."))
		return
	}

	key, ok := h.signingKey(w, r, rp, body.KeyToSign)
	if !ok {
		return
	}

	q := azurestorage.NewAccountSAS(rp.ResourceName, key, &azurestorage.SASFields{
		Services: body.SignedServices, ResourceTypes: body.SignedResourceTypes, Permission: body.SignedPermission,
		Start: sasTime(body.SignedStart), Expiry: sasTime(body.SignedExpiry), IP: body.SignedIP, Protocol: body.SignedProtocol,
	})

	azurearm.WriteJSON(w, http.StatusOK, map[string]string{"accountSasToken": q.Encode()})
}

// listServiceSas serves POST …/ListServiceSas: a service SAS for a blob
// container or blob, signed with the account key, in the layout of
// https://learn.microsoft.com/en-us/rest/api/storageservices/create-service-sas.
func (h *Handler) listServiceSas(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body armServiceSasRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if missing := firstMissing(map[string]string{"canonicalizedResource": body.CanonicalizedResource}); missing != "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonMissingRequiredParameter,
			"Required parameter "+missing+" is missing (null)."))
		return
	}

	if body.SignedIdentifier == "" && (body.SignedPermission == "" || body.SignedExpiry == "") {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonMissingRequiredParameter,
			"signedPermission and signedExpiry are required without a signedIdentifier."))
		return
	}

	key, ok := h.signingKey(w, r, rp, body.KeyToSign)
	if !ok {
		return
	}

	q := azurestorage.NewServiceSAS(azurestorage.BlobService, key, &azurestorage.SASFields{
		CanonicalizedStorage: body.CanonicalizedResource, Resource: body.SignedResource, Identifier: body.SignedIdentifier,
		Permission: body.SignedPermission, Start: sasTime(body.SignedStart), Expiry: sasTime(body.SignedExpiry),
		IP: body.SignedIP, Protocol: body.SignedProtocol,
	})

	azurearm.WriteJSON(w, http.StatusOK, map[string]string{"serviceSasToken": q.Encode()})
}

// revokeUserDelegationKeys serves POST …/revokeUserDelegationKeys. cloudemu
// does not issue user delegation keys, so there is nothing to revoke; the call
// succeeds with an empty 200 as in real Azure.
func (*Handler) revokeUserDelegationKeys(w http.ResponseWriter, _ *http.Request, _ *azurearm.ResourcePath) {
	w.WriteHeader(http.StatusOK)
}

// signingKey returns the account key named keyToSign (key1 when
// empty).
func (h *Handler) signingKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, keyToSign string) (string, bool) {
	if h.keys == nil {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "key management not supported"))
		return "", false
	}

	keys, err := h.keys.ListStorageAccountKeys(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return "", false
	}

	if keyToSign == "" {
		keyToSign = "key1"
	}

	for _, k := range keys {
		if strings.EqualFold(k.KeyName, keyToSign) {
			return k.Value, true
		}
	}

	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidValuesForRequestParameters,
		"Values for request parameters are invalid: keyToSign."))

	return "", false
}

// sasTime renders an ARM date-time as the ISO 8601 UTC form a SAS carries.
// A value that does not parse is used as given.
func sasTime(v string) string {
	if v == "" {
		return ""
	}

	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return v
	}

	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// firstMissing returns the name of the first empty required field, in name
// order, or "" when all are set.
func firstMissing(fields map[string]string) string {
	missing := ""

	for name, v := range fields {
		if v == "" && (missing == "" || name < missing) {
			missing = name
		}
	}

	return missing
}
