package gcpauth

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
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// Claims is the part of a service-account JWT the emulator reads.
type Claims struct {
	Iss   string `json:"iss"`
	Sub   string `json:"sub"`
	Aud   string `json:"aud"`
	Scope string `json:"scope"`
	Iat   int64  `json:"iat"`
	Exp   int64  `json:"exp"`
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

	if err := decodeJSONSegment(parts[0], &out.header); err != nil {
		return nil, errMalformedJWT
	}

	if err := decodeJSONSegment(parts[1], &out.claims); err != nil {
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

func decodeJSONSegment(seg string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(seg, "="))
	if err != nil {
		return err
	}

	return json.Unmarshal(raw, v)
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
