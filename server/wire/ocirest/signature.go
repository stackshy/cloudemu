package ocirest

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	// signatureScheme starts the Authorization header of a signed OCI request.
	signatureScheme = "Signature "
	// signatureAlgorithm is the only algorithm OCI signs with.
	signatureAlgorithm = "rsa-sha256"
	// maxSignatureSkew is how far a signed request's date may be from now.
	maxSignatureSkew = 5 * time.Minute

	headerRequestTarget = "(request-target)"
	headerHost          = "host"
	headerDate          = "date"
	headerXDate         = "x-date"
	headerContentSHA256 = "x-content-sha256"
	headerContentLength = "content-length"
	headerContentType   = "content-type"

	// objectStoragePrefix roots every Object Storage path: /n/{namespace}/...
	objectStoragePrefix = "/n/"
	// objectPathParts is how many segments follow the prefix in an object
	// path: {namespace}, b, {bucket}, o or u, {object}.
	objectPathParts = 5
)

// Errors a request signature fails with.
var (
	ErrNoSignature  = errors.New("ocirest: the request carries no OCI signature")
	ErrBadSignature = errors.New("ocirest: malformed OCI signature")
	ErrSignature    = errors.New("ocirest: the OCI signature does not verify")
)

// Signature is an OCI request signature, the HTTP Signatures scheme
// (draft-cavage-http-signatures-08) every OCI SDK and the CLI sign with.
type Signature struct {
	KeyID     string   // "<tenancy OCID>/<user OCID>/<key fingerprint>"
	Algorithm string   // rsa-sha256
	Headers   []string // the signed headers, in signing order, lower case
	Value     []byte   // the RSA-SHA256 signature
}

// ParseSignature reads the signature of an "Authorization: Signature ..."
// header.
func ParseSignature(r *http.Request) (*Signature, error) {
	h := r.Header.Get("Authorization")
	if len(h) < len(signatureScheme) || !strings.EqualFold(h[:len(signatureScheme)], signatureScheme) {
		return nil, ErrNoSignature
	}

	params, ok := parseSignatureParams(h[len(signatureScheme):])
	if !ok {
		return nil, ErrBadSignature
	}

	value, err := base64.StdEncoding.DecodeString(params["signature"])
	if err != nil || len(value) == 0 || params["keyId"] == "" {
		return nil, ErrBadSignature
	}

	sig := &Signature{KeyID: params["keyId"], Algorithm: params["algorithm"], Value: value}

	// Without a headers parameter only the date is signed.
	sig.Headers = []string{headerDate}
	if hs := params["headers"]; hs != "" {
		sig.Headers = strings.Fields(strings.ToLower(hs))
	}

	return sig, nil
}

// parseSignatureParams splits `k1="v1",k2="v2"` into a map.
func parseSignatureParams(s string) (map[string]string, bool) {
	out := map[string]string{}

	for s = strings.TrimSpace(s); s != ""; {
		key, rest, found := strings.Cut(s, `="`)
		if !found {
			return nil, false
		}

		value, rest, found := strings.Cut(rest, `"`)
		if !found {
			return nil, false
		}

		out[strings.TrimSpace(key)] = value
		s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), ","))
	}

	return out, true
}

// Verify checks the signature of r against pub. The signature must cover the
// request target, the host and the date (or x-date), and on a POST, PUT or
// PATCH the body headers too; the date must be within five minutes of now, and when
// x-content-sha256 is signed it must be the hash of body, the buffered request
// body.
func (sig *Signature) Verify(r *http.Request, body []byte, pub *rsa.PublicKey, now time.Time) error {
	if sig.Algorithm != "" && sig.Algorithm != signatureAlgorithm {
		return ErrBadSignature
	}

	if !slices.Contains(sig.Headers, headerRequestTarget) || !slices.Contains(sig.Headers, headerHost) {
		return ErrSignature
	}

	if !coversBody(r, sig.Headers) {
		return ErrSignature
	}

	if err := checkSignedDate(r, sig.Headers, now); err != nil {
		return err
	}

	if slices.Contains(sig.Headers, headerContentSHA256) {
		sum := sha256.Sum256(body)
		if r.Header.Get("X-Content-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
			return ErrSignature
		}
	}

	digest := sha256.Sum256([]byte(signingString(r, sig.Headers)))

	if rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig.Value) != nil {
		return ErrSignature
	}

	return nil
}

// coversBody reports whether the signature covers the body headers OCI's
// signing spec requires on a POST, PUT or PATCH: x-content-sha256,
// content-type and content-length, so the body cannot change under the
// signature. PutObject and UploadPart stream their body and need only the
// generic headers, which is how the SDKs sign them.
func coversBody(r *http.Request, headers []string) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPatch:
	case http.MethodPut:
		if isObjectUpload(r.URL.Path) {
			return true
		}
	default:
		return true
	}

	for _, name := range [...]string{headerContentSHA256, headerContentType, headerContentLength} {
		if !slices.Contains(headers, name) {
			return false
		}
	}

	return true
}

// isObjectUpload reports whether path is a PutObject
// (/n/{namespace}/b/{bucket}/o/{object}) or UploadPart
// (/n/{namespace}/b/{bucket}/u/{object}) path. An object name may hold
// slashes.
func isObjectUpload(path string) bool {
	rest, ok := strings.CutPrefix(path, objectStoragePrefix)
	if !ok {
		return false
	}

	parts := strings.SplitN(rest, "/", objectPathParts)

	return len(parts) == objectPathParts && parts[0] != "" && parts[1] == "b" && parts[2] != "" &&
		(parts[3] == "o" || parts[3] == "u") && parts[4] != ""
}

// checkSignedDate requires a signed date or x-date header within the skew.
func checkSignedDate(r *http.Request, headers []string, now time.Time) error {
	name := headerDate
	if slices.Contains(headers, headerXDate) {
		name = headerXDate
	} else if !slices.Contains(headers, headerDate) {
		return ErrSignature
	}

	at, err := http.ParseTime(r.Header.Get(name))
	if err != nil {
		return ErrSignature
	}

	if d := now.Sub(at); d > maxSignatureSkew || d < -maxSignatureSkew {
		return ErrSignature
	}

	return nil
}

// signingString is the text the signature covers: one "name: value" line per
// signed header.
func signingString(r *http.Request, headers []string) string {
	lines := make([]string, len(headers))

	for i, name := range headers {
		var value string

		switch name {
		case headerRequestTarget:
			value = strings.ToLower(r.Method) + " " + requestTarget(r)
		case headerHost:
			value = r.Host
		default:
			value = r.Header.Get(name)
		}

		lines[i] = name + ": " + value
	}

	return strings.Join(lines, "\n")
}

// requestTarget is the path and query exactly as the client sent them.
func requestTarget(r *http.Request) string {
	if strings.HasPrefix(r.RequestURI, "/") {
		return r.RequestURI
	}

	return r.URL.RequestURI()
}
