package eventgrid

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	headerSASKey   = "Aeg-Sas-Key"
	headerSASToken = "Aeg-Sas-Token" //nolint:gosec // header name, not a credential
	// sasExpiryLayout is the en-US date format Event Grid SAS tokens carry in e=.
	sasExpiryLayout = "1/2/2006 3:04:05 PM"
	bearerPrefix    = "Bearer "
	sasAuthPrefix   = "SharedAccessSignature "
	sharedKeyPrefix = "SharedAccessKey "
)

// publishAuthorized reports whether r carries a credential Event Grid accepts
// for a resource whose access keys are keys: an aeg-sas-key (or, on a
// namespace, "Authorization: SharedAccessKey") equal to one of the keys, an
// aeg-sas-token (or "Authorization: SharedAccessSignature") signed with one of
// them and not expired, or a Microsoft Entra bearer token. Bearer tokens are
// accepted without verification, like the ARM endpoint.
func publishAuthorized(r *http.Request, keys []string, now time.Time) bool {
	if k := r.Header.Get(headerSASKey); k != "" {
		return keyMatches(k, keys)
	}

	if t := r.Header.Get(headerSASToken); t != "" {
		return sasTokenValid(t, keys, now)
	}

	auth := r.Header.Get("Authorization")

	switch {
	case strings.HasPrefix(auth, bearerPrefix):
		return strings.TrimSpace(auth[len(bearerPrefix):]) != ""
	case strings.HasPrefix(auth, sasAuthPrefix):
		return sasTokenValid(auth[len(sasAuthPrefix):], keys, now)
	case strings.HasPrefix(auth, sharedKeyPrefix):
		return keyMatches(auth[len(sharedKeyPrefix):], keys)
	}

	return false
}

func keyMatches(candidate string, keys []string) bool {
	for _, k := range keys {
		if k != "" && hmac.Equal([]byte(candidate), []byte(k)) {
			return true
		}
	}

	return false
}

// sasTokenValid checks an Event Grid SAS token "r={resource}&e={expiry}&s={sig}",
// where sig is base64(HMAC-SHA256(base64-decoded key, "r=...&e=...")) with both
// values URL-encoded as the client sent them.
func sasTokenValid(token string, keys []string, now time.Time) bool {
	unsigned, sigPart, ok := strings.Cut(token, "&s=")
	if !ok {
		return false
	}

	sig, err := url.QueryUnescape(sigPart)
	if err != nil {
		return false
	}

	if expired(unsigned, now) {
		return false
	}

	for _, k := range keys {
		raw, derr := base64.StdEncoding.DecodeString(k)
		if derr != nil {
			continue
		}

		mac := hmac.New(sha256.New, raw)
		mac.Write([]byte(unsigned))

		if hmac.Equal([]byte(base64.StdEncoding.EncodeToString(mac.Sum(nil))), []byte(sig)) {
			return true
		}
	}

	return false
}

// expired reports whether the e= value of an unsigned SAS token is in the past.
// An expiry the emulator cannot parse is not treated as expired.
func expired(unsigned string, now time.Time) bool {
	vals, err := url.ParseQuery(unsigned)
	if err != nil {
		return false
	}

	t, err := time.Parse(sasExpiryLayout, vals.Get("e"))
	if err != nil {
		return false
	}

	return now.After(t)
}
