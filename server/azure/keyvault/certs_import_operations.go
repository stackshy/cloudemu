package keyvault

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// importCertRequest is the ImportCertificate body. Value is base64 PKCS#12 or
// PEM text, as the policy's secret content type says.
type importCertRequest struct {
	Value      string                   `json:"value"`
	Pwd        string                   `json:"pwd"`
	Policy     json.RawMessage          `json:"policy"`
	Attributes *setSecretAttributesJSON `json:"attributes"`
	Tags       map[string]string        `json:"tags"`
}

// updateCertRequest is the UpdateCertificate body. A nil Tags pointer leaves
// the tags alone; an empty object clears them.
type updateCertRequest struct {
	Policy     json.RawMessage          `json:"policy"`
	Attributes *setSecretAttributesJSON `json:"attributes"`
	Tags       *map[string]string       `json:"tags"`
}

func (h *CertsHandler) importCertificate(w http.ResponseWriter, r *http.Request, name string) {
	var req importCertRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if req.Value == "" {
		writeCErr(w, cerrors.New(cerrors.InvalidArgument, "Certificate value is required."))
		return
	}

	params := secretsdriver.KVImportCertificateParams{
		Value:      []byte(req.Value),
		Password:   req.Pwd,
		Tags:       req.Tags,
		Attributes: attrsFromRequest(req.Attributes),
		PolicyRaw:  req.Policy,
	}

	if len(req.Policy) > 0 {
		var policy certPolicyParse
		if err := json.Unmarshal(req.Policy, &policy); err != nil {
			writeCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid certificate policy"))
			return
		}

		if sp := policy.SecretProps; sp != nil {
			params.ContentType = sp.ContentType
		}
	}

	cert, err := h.kv.ImportCertificate(r.Context(), vaultFromRequest(r), name, &params)
	if err != nil {
		writeCertErr(w, err)
		return
	}

	writeJSON(w, toCertBundle(r, cert))
}

func (h *CertsHandler) updateCertificate(w http.ResponseWriter, r *http.Request, name, version string) {
	var req updateCertRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	patch := secretsdriver.KVCertificatePatch{PolicyRaw: req.Policy}

	if req.Attributes != nil {
		patch.Enabled = req.Attributes.Enabled
	}

	if req.Tags != nil {
		patch.Tags, patch.SetTags = *req.Tags, true
	}

	cert, err := h.kv.UpdateCertificate(r.Context(), vaultFromRequest(r), name, version, &patch)
	if err != nil {
		writeCertErr(w, err)
		return
	}

	writeJSON(w, toCertBundle(r, cert))
}

func (h *CertsHandler) updateCertificatePolicy(w http.ResponseWriter, r *http.Request, name string) {
	var req json.RawMessage
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	policy, err := h.kv.UpdateCertificatePolicy(r.Context(), vaultFromRequest(r), name, req)
	if err != nil {
		writeCertErr(w, err)
		return
	}

	writeJSON(w, json.RawMessage(policy))
}

// backupCertificate handles POST /certificates/{name}/backup.
func (h *CertsHandler) backupCertificate(w http.ResponseWriter, r *http.Request, name string) {
	blob, err := h.kv.BackupCertificate(r.Context(), vaultFromRequest(r), name)
	if err != nil {
		writeCertErr(w, err)
		return
	}

	writeJSON(w, backupResultJSON{Value: base64.RawURLEncoding.EncodeToString(blob)})
}

// restoreCertificate handles POST /certificates/restore.
func (h *CertsHandler) restoreCertificate(w http.ResponseWriter, r *http.Request) {
	blob, ok := decodeRestoreBlob(w, r, "certificate")
	if !ok {
		return
	}

	cert, err := h.kv.RestoreCertificate(r.Context(), vaultFromRequest(r), blob)
	if err != nil {
		writeCertErr(w, err)
		return
	}

	writeJSON(w, toCertBundle(r, cert))
}
