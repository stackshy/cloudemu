package azure

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	eventgridsrv "github.com/stackshy/cloudemu/v2/server/azure/eventgrid"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// eventGridAudience is the resource of an Entra token for Event Grid.
const eventGridAudience = "https://eventgrid.azure.net"

const (
	headerSASKey   = "Aeg-Sas-Key"
	headerSASToken = "Aeg-Sas-Token" //nolint:gosec // header name, not a credential
	// sasExpiryLayout is the en-US date format Event Grid SAS tokens carry in e=.
	sasExpiryLayout = "1/2/2006 3:04:05 PM"
	bearerPrefix    = "Bearer "
	sasAuthPrefix   = "SharedAccessSignature "
	sharedKeyPrefix = "SharedAccessKey "
)

// eventGridKeys is a handler of an Event Grid endpoint, which knows the access
// keys of the topic or namespace name. checked is false for a name without
// keys: one that does not exist, or a backend that keeps none.
type eventGridKeys interface {
	AccessKeys(ctx context.Context, name string) (keys []string, checked bool, err error)
}

// localAuthSwitch is a handler whose resources can refuse access keys and SAS
// tokens.
type localAuthSwitch interface {
	LocalAuthDisabled(ctx context.Context, name string) bool
}

// eventGridAuthenticator checks the callers of an Event Grid endpoint: an access
// key, a SAS token or an Entra token. Event Grid keys are checked with
// authentication off too.
type eventGridAuthenticator struct {
	tokens    iamdriver.AzureTokens
	dataPlane dataPlaneScope
	clock     config.Clock
}

// Scope implements server.Authenticator.
func (a eventGridAuthenticator) Scope(r *http.Request, c *server.Call) error {
	h, ok := handlerAs[eventGridKeys](c)
	if !ok {
		return nil
	}

	p, _ := a.dataPlane.parent(c.Route, r)

	keys, checked, err := h.AccessKeys(r.Context(), p.Key)
	if err != nil {
		return err
	}

	if !checked || publishAuthorized(r, keys, a.clock.Now()) {
		return nil
	}

	return errEventGridAuth(c)
}

// Authenticate implements server.Authenticator. Scope checked the key or the
// signature of a SAS token; what is left is the Entra token, the expiry in every
// form, and a topic that takes no keys.
func (a eventGridAuthenticator) Authenticate(r *http.Request, c *server.Call) (context.Context, error) {
	if r.Header.Get(headerSASKey) == "" && r.Header.Get(headerSASToken) == "" {
		if _, ok := bearerToken(r); ok {
			return bearerAuthenticator{tokens: a.tokens, audiences: []string{eventGridAudience}}.Authenticate(r, c)
		}

		if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, sasAuthPrefix) && !strings.HasPrefix(auth, sharedKeyPrefix) {
			return nil, errEventGridAuth(c)
		}
	}

	if token, ok := sasToken(r); ok && !sasCurrent(token, a.clock.Now()) {
		return nil, errEventGridAuth(c)
	}

	p, _ := a.dataPlane.parent(c.Route, r)

	if h, ok := handlerAs[localAuthSwitch](c); ok && h.LocalAuthDisabled(r.Context(), p.Key) {
		return nil, cerrors.NewReason(cerrors.Unauthenticated, azurearm.ReasonUnauthorized,
			"Local authentication is disabled for "+p.Key+". Use a Microsoft Entra token.")
	}

	return authctx.WithCaller(r.Context(), authctx.Caller{Cloud: cloudName, Kind: authctx.KindApp, ID: p.Key, Display: p.Key}), nil
}

func errEventGridAuth(c *server.Call) error {
	accepted := "Authorization: SharedAccessKey, Authorization: SharedAccessSignature, or a Microsoft Entra bearer token."
	if _, ok := handlerAs[*eventgridsrv.PublishHandler](c); ok {
		accepted = "aeg-sas-token, aeg-sas-key."
	}

	return cerrors.NewReason(cerrors.Unauthenticated, azurearm.ReasonUnauthorized,
		"Request must contain one of the following authorization signature: "+accepted)
}

// publishAuthorized reports whether r carries a credential Event Grid accepts
// for a resource whose access keys are keys: an aeg-sas-key (or, on a
// namespace, "Authorization: SharedAccessKey") equal to one of the keys, an
// aeg-sas-token (or "Authorization: SharedAccessSignature") signed with one of
// them and not expired, or a Microsoft Entra bearer token. Bearer tokens are
// accepted here; Authenticate verifies them.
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

// sasToken returns the SAS token r signs in with. An access key goes first.
func sasToken(r *http.Request) (string, bool) {
	if r.Header.Get(headerSASKey) != "" {
		return "", false
	}

	if t := r.Header.Get(headerSASToken); t != "" {
		return t, true
	}

	return strings.CutPrefix(r.Header.Get("Authorization"), sasAuthPrefix)
}

// sasCurrent reports whether the expiry of a SAS token is still ahead. The
// service takes more forms than sasExpiryLayout, and each SDK writes its own.
// An expiry without a time zone is in UTC, and one nobody can read is refused.
func sasCurrent(token string, now time.Time) bool {
	unsigned, _, _ := strings.Cut(token, "&s=")

	vals, err := url.ParseQuery(unsigned)
	if err != nil {
		return false
	}

	// Newer en-US locale data has a narrow no-break space before PM.
	expiry := strings.ReplaceAll(vals.Get("e"), "\u202f", " ")

	for _, layout := range []string{
		"1/2/2006 3:4:5 PM",         // JavaScript, Java
		"1/2/2006 3:4:5 PM -07:00",  // .NET
		time.DateTime,               // Python
		"2006-01-02 15:04:05-07:00", // Python with a time zone
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, expiry); err == nil {
			return !now.After(t)
		}
	}

	return false
}

// expired reports whether the e= value of an unsigned SAS token is in the past.
// It runs with authentication off too, so an expiry in another form than
// sasExpiryLayout is left to sasCurrent.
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
