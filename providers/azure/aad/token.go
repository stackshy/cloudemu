// Package aad mints and checks the emulator's Azure AD (Entra ID) access
// tokens on the provider's clock.
package aad

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// tokenLifetime is how long an issued access token is valid. One hour matches
// a real Entra ID access token.
const tokenLifetime = time.Hour

// defaultAppID is the appid claim of a token request that names no client.
const defaultAppID = "00000000-0000-0000-0000-000000000001"

// bootstrapObjectID is the service-principal object id (oid claim) of every
// issued token. A stable GUID lets azurerm read the object id from the token,
// so it never falls back to a Microsoft Graph lookup.
const bootstrapObjectID = "22222222-2222-2222-2222-222222222222"

// databricksResourceID is the Entra ID application id of Azure Databricks.
// `az account get-access-token --resource` and the Databricks SDKs ask for
// tokens with this GUID (or "<guid>/.default"), so Entra issues it as aud.
// Doc: https://learn.microsoft.com/en-us/azure/databricks/dev-tools/auth/entra-id-tokens
const databricksResourceID = "2ff814a6-3304-4ab8-85cb-cd0e6f879c1d"

// Issuer mints and checks access tokens (driver.AzureTokens). Tokens carry a
// fixed placeholder signature: the emulator has no Entra ID signing key, so
// VerifyToken checks a token's structure and claims, not its signature, and
// accepts tokens built elsewhere the same way.
type Issuer struct {
	clock config.Clock
}

var _ driver.AzureTokens = (*Issuer)(nil)

// NewIssuer returns an issuer on clock, the provider's clock.
func NewIssuer(clock config.Clock) *Issuer {
	return &Issuer{clock: clock}
}

// issuedClaims are the claims of an issued token: enough for a client to
// resolve the principal (oid, tid, appid) without a Graph lookup.
type issuedClaims struct {
	Audience  string `json:"aud"`
	Issuer    string `json:"iss"`
	IssuedAt  int64  `json:"iat"`
	NotBefore int64  `json:"nbf"`
	Expires   int64  `json:"exp"`
	ObjectID  string `json:"oid"`
	Subject   string `json:"sub"`
	TenantID  string `json:"tid"`
	AppID     string `json:"appid"`
	AZP       string `json:"azp"`
	IDType    string `json:"idtyp"`
	Version   string `json:"ver"`
}

// IssueToken mints an access token for g. iat, nbf and exp come from the
// issuer's clock.
func (i *Issuer) IssueToken(g driver.AzureTokenGrant) driver.AzureAccessToken {
	appID := g.AppID
	if appID == "" {
		appID = defaultAppID
	}

	now := i.clock.Now()

	token := signedJWT(&issuedClaims{
		Audience:  g.Audience,
		Issuer:    "https://sts.windows.net/" + g.Tenant + "/",
		IssuedAt:  now.Unix(),
		NotBefore: now.Unix(),
		Expires:   now.Add(tokenLifetime).Unix(),
		ObjectID:  bootstrapObjectID,
		Subject:   bootstrapObjectID,
		TenantID:  g.Tenant,
		AppID:     appID,
		AZP:       appID,
		IDType:    "app",
		Version:   "1.0",
	})

	return driver.AzureAccessToken{Token: token, Lifetime: tokenLifetime}
}

// RequestToken checks g.GrantType against the OAuth2 grant types supported by
// Entra ID on the emulator's token endpoint and mints a token when accepted.
// An empty grant_type remains accepted for compatibility.
func (i *Issuer) RequestToken(g driver.AzureTokenGrant) (driver.AzureAccessToken, error) {
	switch g.GrantType {
	case "",
		"client_credentials",
		"authorization_code",
		"refresh_token",
		"password",
		"urn:ietf:params:oauth:grant-type:jwt-bearer",
		"urn:ietf:params:oauth:grant-type:device_code",
		"urn:ietf:params:oauth:grant-type:saml2-bearer":
		return i.IssueToken(g), nil
	default:
		return driver.AzureAccessToken{}, cerrors.NewReason(cerrors.InvalidArgument, "unsupported_grant_type", "The provided grant_type is not supported.")
	}
}

// VerifyToken checks a bearer token sent to ownHost, the address the request
// arrived on: a three-part JWT, an accepted Azure audience, not expired on the
// issuer's clock, and a principal claim. Its error message says which check
// failed.
func (i *Issuer) VerifyToken(token, ownHost string) (driver.AzureTokenPrincipal, error) {
	return i.verify(token, func(audiences []string) bool { return acceptedAudience(audiences, ownHost) })
}

// spnPrefix starts the audience of a v1 token for an application id.
const spnPrefix = "spn:"

// VerifyTokenFor is VerifyToken for a service that takes only tokens whose
// audience is application, an application id.
func (i *Issuer) VerifyTokenFor(token, application string) (driver.AzureTokenPrincipal, error) {
	return i.verify(token, func(audiences []string) bool {
		return slices.ContainsFunc(audiences, func(aud string) bool {
			return strings.EqualFold(strings.TrimPrefix(aud, spnPrefix), application)
		})
	})
}

func (i *Issuer) verify(token string, accepted func(audiences []string) bool) (driver.AzureTokenPrincipal, error) {
	c, err := parseClaims(token)
	if err != nil {
		return driver.AzureTokenPrincipal{}, cerrors.New(cerrors.PermissionDenied, "Bearer token is malformed: "+err.Error())
	}

	if !accepted(c.audiences()) {
		return driver.AzureTokenPrincipal{}, cerrors.New(cerrors.PermissionDenied,
			"Bearer token audience is not an accepted Azure audience")
	}

	if c.expired(i.clock.Now()) {
		return driver.AzureTokenPrincipal{}, cerrors.New(cerrors.PermissionDenied, "Bearer token has expired")
	}

	p, ok := c.principal()
	if !ok {
		return driver.AzureTokenPrincipal{}, cerrors.New(cerrors.PermissionDenied,
			"Bearer token carries no principal claim (oid, appid, azp or sub)")
	}

	return p, nil
}

// signedJWT builds header.payload.signature with a fixed placeholder
// signature. Clients only decode the payload.
func signedJWT(c *issuedClaims) string {
	header := segment(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "cloudemu"})
	payload := segment(c)
	signature := base64.RawURLEncoding.EncodeToString([]byte("cloudemu"))

	return header + "." + payload + "." + signature
}

// segment JSON-marshals v and base64url-encodes it without padding.
func segment(v any) string {
	b, _ := json.Marshal(v)

	return base64.RawURLEncoding.EncodeToString(b)
}

// tokenClaims are the claims VerifyToken reads. aud stays raw: Azure tokens carry
// it as a string (v1) or an array of strings (v2, multi-resource).
type tokenClaims struct {
	Aud   json.RawMessage `json:"aud"`
	Exp   *float64        `json:"exp"`
	Oid   string          `json:"oid"`
	Appid string          `json:"appid"`
	Azp   string          `json:"azp"`
	Sub   string          `json:"sub"`
	Tid   string          `json:"tid"`
}

// errNotThreeParts marks a token that is not a well-formed three-part JWT.
var errNotThreeParts = errors.New("not a three-part JWT")

// parseClaims decodes the payload of a three-part JWT without checking its
// signature.
func parseClaims(token string) (*tokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, errNotThreeParts
	}

	payload, err := decodeSegment(parts[1])
	if err != nil {
		return nil, err
	}

	var c tokenClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, err
	}

	return &c, nil
}

// decodeSegment base64url-decodes a JWT segment with or without "=" padding.
func decodeSegment(seg string) ([]byte, error) {
	if b, err := base64.RawURLEncoding.DecodeString(seg); err == nil {
		return b, nil
	}

	return base64.URLEncoding.DecodeString(seg)
}

// audiences returns aud as a list, whether it is a string or an array.
func (c *tokenClaims) audiences() []string {
	if len(c.Aud) == 0 {
		return nil
	}

	var single string
	if json.Unmarshal(c.Aud, &single) == nil {
		return []string{single}
	}

	var many []string
	if json.Unmarshal(c.Aud, &many) == nil {
		return many
	}

	return nil
}

// expired reports whether a set exp is before now. An absent or non-positive
// exp is accepted, so a hand-built token without an expiry still passes.
func (c *tokenClaims) expired(now time.Time) bool {
	if c.Exp == nil || *c.Exp <= 0 {
		return false
	}

	return time.Unix(int64(*c.Exp), 0).Before(now)
}

// principal resolves the caller: the object id first, then the application id
// (appid, else azp), then the subject.
func (c *tokenClaims) principal() (driver.AzureTokenPrincipal, bool) {
	appID := c.Appid
	if appID == "" {
		appID = c.Azp
	}

	switch {
	case c.Oid != "":
		return driver.AzureTokenPrincipal{ObjectID: c.Oid, AppID: appID, TenantID: c.Tid}, true
	case appID != "":
		return driver.AzureTokenPrincipal{AppID: appID, TenantID: c.Tid}, true
	case c.Sub != "":
		return driver.AzureTokenPrincipal{ObjectID: c.Sub, AppID: appID, TenantID: c.Tid}, true
	default:
		return driver.AzureTokenPrincipal{}, false
	}
}

// acceptedAudience reports whether any audience is an accepted Azure audience:
// the ARM, Graph or Databricks resource (with or without a trailing slash), a
// data-plane resource under a known Azure host suffix, or the emulator's own
// address. The token endpoint writes the last one when a request names no
// resource, so it is accepted only when its host and port equal ownHost.
// Unknown GUIDs, api:// URIs and foreign hosts are rejected.
func acceptedAudience(auds []string, ownHost string) bool {
	host := strings.ToLower(ownHost)

	armAudiences := map[string]bool{
		"https://management.azure.com":        true,
		"https://management.core.windows.net": true,
		"https://graph.microsoft.com":         true,
		"https://graph.windows.net":           true,
		databricksResourceID:                  true,
	}

	azureHostSuffixes := []string{
		".azure.com", ".azure.net", ".windows.net",
		".microsoftonline.com", ".microsoft.com", ".azurewebsites.net",
	}

	for _, aud := range auds {
		normalized := strings.ToLower(strings.TrimRight(strings.TrimSpace(aud), "/"))
		if normalized == "" {
			continue
		}

		if armAudiences[normalized] {
			return true
		}

		u, err := url.Parse(normalized)
		if err != nil || u.Host == "" {
			continue
		}

		if u.Host == host {
			return true
		}

		for _, suffix := range azureHostSuffixes {
			if strings.HasSuffix(u.Host, suffix) {
				return true
			}
		}
	}

	return false
}
