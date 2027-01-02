package oauth

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// jwtHeader is the part of a JWT header the verifier reads.
type jwtHeader struct {
	Alg string
	Kid string
}

// Claims is the part of a service-account JWT the emulator reads.
type Claims struct {
	Iss            string
	Sub            string
	Aud            string
	TargetAudience string
	Scope          string
	Iat            int64
	Exp            int64
}

// parsedJWT is a JWT split into its decoded parts, signature unverified.
type parsedJWT struct {
	header  jwtHeader
	claims  Claims
	signing []byte // "<header>.<payload>", the signed bytes
	sig     []byte
}

var errMalformedJWT = errors.New("malformed JWT")

const jwtParts = 3

// parseJWT splits and decodes a compact RS256 JWT without verifying it.
func parseJWT(token string) (*parsedJWT, error) {
	parts := strings.Split(token, ".")
	if len(parts) != jwtParts {
		return nil, errMalformedJWT
	}

	var out parsedJWT

	if err := decodeJSONSegment(parts[0], map[string]any{
		"alg": &out.header.Alg, "kid": &out.header.Kid,
	}); err != nil {
		return nil, errMalformedJWT
	}

	if err := decodeJSONSegment(parts[1], map[string]any{
		"iss": &out.claims.Iss, "sub": &out.claims.Sub, "aud": &out.claims.Aud,
		"target_audience": &out.claims.TargetAudience,
		"scope":           &out.claims.Scope, "iat": &out.claims.Iat, "exp": &out.claims.Exp,
	}); err != nil {
		return nil, errMalformedJWT
	}

	sig, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[2], "="))
	if err != nil || len(sig) == 0 {
		return nil, errMalformedJWT
	}

	if out.header.Alg != "RS256" {
		return nil, errMalformedJWT
	}

	out.signing = []byte(parts[0] + "." + parts[1])
	out.sig = sig

	return &out, nil
}

// decodeJSONSegment decodes the named members of a JSON object into the pointers
// of fields. Names match exactly, as RFC 7519 requires; decoding into a struct
// would also take "Exp" for "exp".
func decodeJSONSegment(seg string, fields map[string]any) error {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(seg, "="))
	if err != nil {
		return err
	}

	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return err
	}

	for name, dst := range fields {
		if v, ok := members[name]; ok {
			if err := json.Unmarshal(v, dst); err != nil {
				return err
			}
		}
	}

	return nil
}

// verify checks the RS256 signature against any of the keys.
func (p *parsedJWT) verify(keys []*rsa.PublicKey) bool {
	digest := sha256.Sum256(p.signing)

	for _, k := range keys {
		if rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], p.sig) == nil {
			return true
		}
	}

	return false
}
