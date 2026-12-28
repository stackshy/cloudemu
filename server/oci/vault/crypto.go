package vault

import (
	"encoding/base64"
	"hash/crc32"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// serveCrypto routes the KMS crypto endpoint. A request names its key in the
// body, so the shared address serves every vault; a vault's own crypto host
// serves only that vault's keys.
func (h *Handler) serveCrypto(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.count() != lenCollection {
		notFound(w, r)
		return
	}

	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	switch rt.seg(idxCollection) {
	case segEncrypt:
		h.encrypt(w, r)
	case segDecrypt:
		h.decrypt(w, r)
	case segGenerate:
		h.generateDataKey(w, r)
	case segSign:
		h.sign(w, r)
	case segVerify:
		h.verify(w, r)
	default:
		ocirest.WriteError(w, r, http.StatusNotImplemented, codeNotImplemented,
			rt.seg(idxCollection)+" is not emulated")
	}
}

func (h *Handler) encrypt(w http.ResponseWriter, r *http.Request) {
	var req encryptRequest

	if !ocirest.DecodeJSON(w, r, &req) || !h.requireKey(w, r, req.KeyID) {
		return
	}

	plaintext, ok := decodeField(w, r, "plaintext", req.Plaintext)
	if !ok {
		return
	}

	out, err := h.extras.Encrypt(r.Context(), &secretsdriver.OCIEncryptInput{
		KeyID:          req.KeyID,
		KeyVersionID:   req.KeyVersionID,
		Algorithm:      req.EncryptionAlgorithm,
		Plaintext:      plaintext,
		AssociatedData: req.AssociatedData,
	})
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, encryptedDataResponse{
		Ciphertext:          encode(out.Ciphertext),
		KeyID:               out.KeyID,
		KeyVersionID:        out.KeyVersionID,
		EncryptionAlgorithm: out.Algorithm,
	})
}

func (h *Handler) decrypt(w http.ResponseWriter, r *http.Request) {
	var req decryptRequest

	if !ocirest.DecodeJSON(w, r, &req) || !h.requireKey(w, r, req.KeyID) {
		return
	}

	ciphertext, ok := decodeField(w, r, "ciphertext", req.Ciphertext)
	if !ok {
		return
	}

	out, err := h.extras.Decrypt(r.Context(), &secretsdriver.OCIDecryptInput{
		KeyID:          req.KeyID,
		KeyVersionID:   req.KeyVersionID,
		Algorithm:      req.EncryptionAlgorithm,
		Ciphertext:     ciphertext,
		AssociatedData: req.AssociatedData,
	})
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, decryptedDataResponse{
		Plaintext:           encode(out.Plaintext),
		PlaintextChecksum:   checksum(out.Plaintext),
		KeyID:               out.KeyID,
		KeyVersionID:        out.KeyVersionID,
		EncryptionAlgorithm: out.Algorithm,
	})
}

func (h *Handler) generateDataKey(w http.ResponseWriter, r *http.Request) {
	var req generateKeyRequest

	if !ocirest.DecodeJSON(w, r, &req) || !h.requireKey(w, r, req.KeyID) {
		return
	}

	if req.KeyShape == nil {
		missingField(w, r, "keyShape")
		return
	}

	if req.IncludePlaintextKey == nil {
		missingField(w, r, "includePlaintextKey")
		return
	}

	out, err := h.extras.GenerateDataKey(r.Context(), &secretsdriver.OCIDataKeyInput{
		KeyID:          req.KeyID,
		Shape:          toProviderShape(*req.KeyShape),
		AssociatedData: req.AssociatedData,
	})
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	resp := generatedKeyResponse{Ciphertext: encode(out.Ciphertext)}

	if *req.IncludePlaintextKey {
		resp.Plaintext = encode(out.Plaintext)
		resp.PlaintextChecksum = checksum(out.Plaintext)
	}

	ocirest.WriteJSON(w, r, http.StatusOK, resp)
}

func (h *Handler) sign(w http.ResponseWriter, r *http.Request) {
	var req signRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	in, ok := h.toSignInput(w, r, &req)
	if !ok {
		return
	}

	out, err := h.extras.Sign(r.Context(), in)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, signedDataResponse{
		KeyID:            out.KeyID,
		KeyVersionID:     out.KeyVersionID,
		Signature:        encode(out.Signature),
		SigningAlgorithm: out.Algorithm,
	})
}

// verify answers 200 for a signature that does not match, with
// isSignatureValid false; only a malformed request is an error.
func (h *Handler) verify(w http.ResponseWriter, r *http.Request) {
	var req verifyRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	in, ok := h.toSignInput(w, r, &req.signRequest)
	if !ok || !requireField(w, r, "keyVersionId", req.KeyVersionID) {
		return
	}

	signature, ok := decodeField(w, r, "signature", req.Signature)
	if !ok {
		return
	}

	valid, err := h.extras.Verify(r.Context(), in, signature)
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, verifiedDataResponse{IsSignatureValid: valid})
}

// toSignInput checks the fields sign and verify share.
func (h *Handler) toSignInput(w http.ResponseWriter, r *http.Request, req *signRequest) (*secretsdriver.OCISignInput, bool) {
	if !h.requireKey(w, r, req.KeyID) ||
		!requireField(w, r, "signingAlgorithm", req.SigningAlgorithm) {
		return nil, false
	}

	message, ok := decodeField(w, r, "message", req.Message)
	if !ok {
		return nil, false
	}

	return &secretsdriver.OCISignInput{
		KeyID:        req.KeyID,
		KeyVersionID: req.KeyVersionID,
		Algorithm:    req.SigningAlgorithm,
		MessageType:  req.MessageType,
		Message:      message,
	}, true
}

// requireKey checks that a request names a key, and one the host it came in on
// serves. An unknown key is left for the operation to report.
func (h *Handler) requireKey(w http.ResponseWriter, r *http.Request, keyID string) bool {
	if !requireField(w, r, "keyId", keyID) {
		return false
	}

	label, ok := endpointLabelOf(r.Host, h.endpointDomain)
	if !ok {
		return true
	}

	keyVault, found := h.extras.KeyVaultID(r.Context(), keyID)
	if !found {
		return true
	}

	if vaultID, found := h.extras.VaultIDByLabel(r.Context(), label); !found || vaultID != keyVault {
		writeDriverError(w, r, cerrors.Newf(cerrors.NotFound, "key %s not found in the vault this endpoint serves", keyID))
		return false
	}

	return true
}

func missingField(w http.ResponseWriter, r *http.Request, name string) {
	ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, name+" is required")
}

func requireField(w http.ResponseWriter, r *http.Request, name, value string) bool {
	if value == "" {
		missingField(w, r, name)
		return false
	}

	return true
}

// decodeField reads a required base64 field.
func decodeField(w http.ResponseWriter, r *http.Request, name string, value *string) ([]byte, bool) {
	if value == nil {
		missingField(w, r, name)
		return nil, false
	}

	raw, err := base64.StdEncoding.DecodeString(*value)
	if err != nil {
		ocirest.WriteError(w, r, http.StatusBadRequest, codeInvalidParameter, name+" is not valid base64")
		return nil, false
	}

	return raw, true
}

func encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// checksum is the CRC-32 of a plaintext, in decimal.
func checksum(b []byte) string {
	return strconv.FormatUint(uint64(crc32.ChecksumIEEE(b)), 10)
}
