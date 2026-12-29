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
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.Unimplemented, rt.seg(idxCollection)+" is not emulated"))
	}
}

func (h *Handler) encrypt(w http.ResponseWriter, r *http.Request) {
	var req encryptRequest

	if !ocirest.DecodeJSON(w, r, &req) {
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

		OCICryptoEndpoint: h.endpointOf(r),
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

	if !ocirest.DecodeJSON(w, r, &req) {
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

		OCICryptoEndpoint: h.endpointOf(r),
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

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	out, err := h.extras.GenerateDataKey(r.Context(), &secretsdriver.OCIDataKeyInput{
		KeyID:            req.KeyID,
		Shape:            deref(toProviderShape(req.KeyShape)),
		AssociatedData:   req.AssociatedData,
		IncludePlaintext: req.IncludePlaintextKey,

		OCICryptoEndpoint: h.endpointOf(r),
	})
	if err != nil {
		writeDriverError(w, r, err)
		return
	}

	resp := generatedKeyResponse{Ciphertext: encode(out.Ciphertext)}

	if out.Plaintext != nil {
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
	if !ok {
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

// toSignInput reads the fields sign and verify share.
func (h *Handler) toSignInput(w http.ResponseWriter, r *http.Request, req *signRequest) (*secretsdriver.OCISignInput, bool) {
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

		OCICryptoEndpoint: h.endpointOf(r),
	}, true
}

// decodeField reads a base64 field. An absent one is nil.
func decodeField(w http.ResponseWriter, r *http.Request, name string, value *string) ([]byte, bool) {
	if value == nil {
		return nil, true
	}

	raw, err := base64.StdEncoding.DecodeString(*value)
	if err != nil {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, name+" is not valid base64"))
		return nil, false
	}

	return raw, true
}

func encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// checksum is the CRC-32 of a plaintext, in decimal.
func checksum(b []byte) string {
	return strconv.FormatUint(uint64(crc32.ChecksumIEEE(b)), 10)
}

// endpointOf names the crypto endpoint the request came in on. The shared address
// is no vault's own.
func (h *Handler) endpointOf(r *http.Request) secretsdriver.OCICryptoEndpoint {
	label, _ := endpointLabelOf(r.Host, h.endpointDomain)

	return secretsdriver.OCICryptoEndpoint{EndpointLabel: label}
}
