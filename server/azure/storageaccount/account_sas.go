package storageaccount

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// sasVersion is the signed storage service version (sv) of the SAS tokens
// listAccountSas and listServiceSas mint.
const sasVersion = "2022-11-02"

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

	start, expiry := sasTime(body.SignedStart), sasTime(body.SignedExpiry)

	toSign := strings.Join([]string{
		rp.ResourceName, body.SignedPermission, body.SignedServices, body.SignedResourceTypes,
		start, expiry, body.SignedIP, body.SignedProtocol, sasVersion, "", "",
	}, "\n")

	q := url.Values{}
	q.Set("sv", sasVersion)
	q.Set("ss", body.SignedServices)
	q.Set("srt", body.SignedResourceTypes)
	q.Set("sp", body.SignedPermission)
	q.Set("se", expiry)
	setIfSet(q, "st", start)
	setIfSet(q, "sip", body.SignedIP)
	setIfSet(q, "spr", body.SignedProtocol)
	q.Set("sig", signSAS(key, toSign))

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

	start, expiry := sasTime(body.SignedStart), sasTime(body.SignedExpiry)

	toSign := strings.Join([]string{
		body.SignedPermission, start, expiry, body.CanonicalizedResource, body.SignedIdentifier,
		body.SignedIP, body.SignedProtocol, sasVersion, body.SignedResource, "", "", "", "", "", "", "",
	}, "\n")

	q := url.Values{}
	q.Set("sv", sasVersion)
	setIfSet(q, "sr", body.SignedResource)
	setIfSet(q, "sp", body.SignedPermission)
	setIfSet(q, "st", start)
	setIfSet(q, "se", expiry)
	setIfSet(q, "si", body.SignedIdentifier)
	setIfSet(q, "sip", body.SignedIP)
	setIfSet(q, "spr", body.SignedProtocol)
	q.Set("sig", signSAS(key, toSign))

	azurearm.WriteJSON(w, http.StatusOK, map[string]string{"serviceSasToken": q.Encode()})
}

// revokeUserDelegationKeys serves POST …/revokeUserDelegationKeys. cloudemu
// does not issue user delegation keys, so there is nothing to revoke; the call
// succeeds with an empty 200 as in real Azure.
func (*Handler) revokeUserDelegationKeys(w http.ResponseWriter, _ *http.Request, _ *azurearm.ResourcePath) {
	w.WriteHeader(http.StatusOK)
}

// signingKey returns the decoded account key named keyToSign (key1 when
// empty).
func (h *Handler) signingKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, keyToSign string) ([]byte, bool) {
	if h.keys == nil {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "key management not supported"))
		return nil, false
	}

	keys, err := h.keys.ListStorageAccountKeys(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return nil, false
	}

	if keyToSign == "" {
		keyToSign = "key1"
	}

	for _, k := range keys {
		if strings.EqualFold(k.KeyName, keyToSign) {
			raw, decErr := base64.StdEncoding.DecodeString(k.Value)
			if decErr != nil {
				raw = []byte(k.Value)
			}

			return raw, true
		}
	}

	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidValuesForRequestParameters,
		"Values for request parameters are invalid: keyToSign."))

	return nil, false
}

func signSAS(key []byte, toSign string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(toSign))

	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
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

func setIfSet(q url.Values, k, v string) {
	if v != "" {
		q.Set(k, v)
	}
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
