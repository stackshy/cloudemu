package iam

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"

	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// signBlob answers both signBlob methods, which share one path: the
// iamcredentials.googleapis.com one takes payload and returns signedBlob, the
// deprecated iam.googleapis.com one takes bytesToSign and returns signature.
// Either way the signature is RSASSA-PKCS1-v1_5 with SHA-256, made with the
// account's Google-managed key.
func (h *Handler) signBlob(w http.ResponseWriter, r *http.Request, email string) {
	var body struct {
		Payload     string `json:"payload"`
		BytesToSign string `json:"bytesToSign"`
		// Delegates is accepted and not checked: cloudemu has no caller identity.
		Delegates []string `json:"delegates"`
	}

	if !decodeJSONBody(w, r, &body) {
		return
	}

	encoded, field := body.Payload, "signedBlob"
	if encoded == "" {
		encoded, field = body.BytesToSign, "signature"
	}

	data, err := decodeProtoBytes(encoded)
	if err != nil || len(data) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "The bytes to sign are required and must be base64-encoded.")
		return
	}

	keyID, priv, ok := h.signingKey(w, r, email)
	if !ok {
		return
	}

	sig, err := signRS256(priv, data)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not sign the blob")
		return
	}

	writeJSON(w, map[string]string{
		jsonKeyID: keyID,
		field:     base64.StdEncoding.EncodeToString(sig),
	})
}

// signJwt signs the claims set in payload, byte for byte as the client sent it,
// with the account's Google-managed key.
func (h *Handler) signJwt(w http.ResponseWriter, r *http.Request, email string) {
	var body struct {
		Payload string `json:"payload"`
		// Delegates is accepted and not checked: cloudemu has no caller identity.
		Delegates []string `json:"delegates"`
	}

	if !decodeJSONBody(w, r, &body) {
		return
	}

	rules, ok := h.credentialRules(w)
	if !ok {
		return
	}

	if err := rules.CheckJWTClaimsGCP(r.Context(), body.Payload); err != nil {
		writeCErr(w, err)
		return
	}

	keyID, priv, ok := h.signingKey(w, r, email)
	if !ok {
		return
	}

	header := `{"alg":"RS256","kid":"` + keyID + `","typ":"JWT"}`
	signingInput := base64.RawURLEncoding.EncodeToString([]byte(header)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte(body.Payload))

	sig, err := signRS256(priv, []byte(signingInput))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not sign the JWT")
		return
	}

	writeJSON(w, map[string]string{
		jsonKeyID:   keyID,
		"signedJwt": signingInput + "." + base64.RawURLEncoding.EncodeToString(sig),
	})
}

// signingKey returns the key that signs for the account, or writes the error
// and returns ok false. A disabled account cannot sign.
func (h *Handler) signingKey(w http.ResponseWriter, r *http.Request, email string) (keyID string, priv *rsa.PrivateKey, ok bool) {
	rules, ok := h.credentialRules(w)
	if !ok {
		return "", nil, false
	}

	if err := rules.CheckAccountEnabledGCP(r.Context(), email); err != nil {
		writeCErr(w, err)
		return "", nil, false
	}

	keyID, priv, err := h.ensureSystemKey(r.Context(), email)
	if err != nil {
		writeCErr(w, err)
		return "", nil, false
	}

	if err := rules.CheckKeyEnabledGCP(r.Context(), keyID); err != nil {
		writeCErr(w, err)
		return "", nil, false
	}

	return keyID, priv, true
}

// ensureSystemKey returns the account's Google-managed key, creating it on
// first use. The key is stored in the IAM driver, so snapshots carry it.
func (h *Handler) ensureSystemKey(ctx context.Context, email string) (string, *rsa.PrivateKey, error) {
	if id, priv, err := h.findSystemKey(ctx, email); err != nil || priv != nil {
		return id, priv, err
	}

	s, ok := h.iam.(iamdriver.GCPExtras)
	maker, makes := h.iam.(iamdriver.GCPKeyMaker)

	if !ok || !makes {
		return "", nil, errNoKeyImporter
	}

	// The candidate is made outside any lock; the provider keeps the first one
	// stored, so concurrent first signatures agree on one key.
	keyID, _, stored, err := maker.NewServiceAccountKeyMaterial(iamdriver.GCPKeyAlgRSA2048, keyTypeSystemManaged)
	if err != nil {
		return "", nil, err
	}

	k, err := s.EnsureSystemManagedKey(ctx, email, keyID, stored)
	if err != nil {
		return "", nil, err
	}

	priv, err := parsePrivateKey(k.SecretAccessKey)

	return k.AccessKeyID, priv, err
}

// findSystemKey returns the account's Google-managed key, or a nil key when it
// has none yet.
func (h *Handler) findSystemKey(ctx context.Context, email string) (string, *rsa.PrivateKey, error) {
	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return "", nil, err
	}

	for i := range keys {
		if keyTypeOf(keys[i].SecretAccessKey) != keyTypeSystemManaged {
			continue
		}

		if priv := privateKeyFromPEM(keys[i].SecretAccessKey); priv != nil {
			return keys[i].AccessKeyID, priv, nil
		}
	}

	return "", nil, nil
}

func signRS256(priv *rsa.PrivateKey, data []byte) ([]byte, error) {
	sum := sha256.Sum256(data)

	return rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
}

// decodeProtoBytes decodes a JSON-encoded bytes field, which Google APIs accept
// in the standard or URL-safe base64 alphabet, padded or not.
func decodeProtoBytes(s string) ([]byte, error) {
	s = strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(s, "="))

	return base64.RawStdEncoding.DecodeString(s)
}
