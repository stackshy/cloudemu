package apigatewayv2

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/apigwcommon"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const (
	authTypeJWT = "JWT"
	authTypeIAM = "AWS_IAM"

	defaultJWTIdentitySource = "$request.header.Authorization"
)

// jwtContext is what a validated JWT contributes to the proxy event's
// requestContext.authorizer.jwt.
type jwtContext struct {
	Claims map[string]string `json:"claims"`
	Scopes []string          `json:"scopes"`
}

// authorize enforces the route's authorization. It returns the JWT context for
// the event, or the response that ends the request. AWS_IAM is accepted without
// signature checks and Lambda (CUSTOM) authorizers are not yet served: a route
// using one answers 500 rather than silently allowing the request.
func (m *Mock) authorize(in *driver.InvokeInput, t *target) (*jwtContext, *driver.InvokeOutput) {
	switch t.route.AuthorizationType {
	case "", defaultAuthorizationType, authTypeIAM:
		return nil, nil
	case authTypeJWT:
		return m.authorizeJWT(in, t)
	default:
		return nil, messageResponse(http.StatusInternalServerError, "Internal Server Error")
	}
}

func (m *Mock) authorizeJWT(in *driver.InvokeInput, t *target) (*jwtContext, *driver.InvokeOutput) {
	if t.authorizer == nil || t.authorizer.JWTConfiguration == nil {
		return nil, messageResponse(http.StatusInternalServerError, "Internal Server Error")
	}

	token, ok := identityToken(t.authorizer.IdentitySource, in)
	if !ok {
		return nil, unauthorized("")
	}

	claims, ok := apigwcommon.JWTClaims(token)
	if !ok || !claimsValid(claims, t.authorizer.JWTConfiguration, m.clockNow().Unix()) {
		return nil, unauthorized(`error="invalid_token"`)
	}

	if want := t.route.AuthorizationScopes; len(want) > 0 && !apigwcommon.HasScope(claims, want) {
		return nil, messageResponse(http.StatusForbidden, "Forbidden")
	}

	return &jwtContext{Claims: apigwcommon.ClaimStrings(claims), Scopes: apigwcommon.TokenScopes(claims)}, nil
}

func unauthorized(detail string) *driver.InvokeOutput {
	out := messageResponse(http.StatusUnauthorized, "Unauthorized")

	challenge := "Bearer"
	if detail != "" {
		challenge += " " + detail
	}

	out.Headers["Www-Authenticate"] = []string{challenge}

	return out
}

// identityToken reads the token from the authorizer's first identity source
// ($request.header.X or $request.querystring.X), without any "Bearer " prefix.
func identityToken(sources []string, in *driver.InvokeInput) (string, bool) {
	src := defaultJWTIdentitySource
	if len(sources) > 0 {
		src = sources[0]
	}

	var v string

	switch {
	case strings.HasPrefix(src, "$request.header."):
		v = header(in.Headers, strings.TrimPrefix(src, "$request.header."))
	case strings.HasPrefix(src, "$request.querystring."):
		q, _ := url.ParseQuery(in.RawQuery)
		v = q.Get(strings.TrimPrefix(src, "$request.querystring."))
	}

	if len(v) > len("bearer ") && strings.EqualFold(v[:len("bearer ")], "bearer ") {
		v = v[len("bearer "):]
	}

	v = strings.TrimSpace(v)

	return v, v != ""
}

// claimsValid checks iss, aud (or client_id when aud is absent), exp, nbf and
// iat as API Gateway does. The signature is not verified: the emulator cannot
// fetch the issuer's jwks_uri.
func claimsValid(claims map[string]any, cfg *driver.JWTConfiguration, now int64) bool {
	if iss, _ := claims["iss"].(string); iss != cfg.Issuer {
		return false
	}

	if !audienceOK(claims, cfg.Audience) {
		return false
	}

	if exp, ok := numericClaim(claims, "exp"); !ok || now >= exp {
		return false
	}

	for _, k := range []string{"nbf", "iat"} {
		if v, ok := numericClaim(claims, k); ok && v > now {
			return false
		}
	}

	return true
}

func audienceOK(claims map[string]any, want []string) bool {
	var have []string

	switch a := claims["aud"].(type) {
	case string:
		have = []string{a}
	case []any:
		for _, e := range a {
			if s, ok := e.(string); ok {
				have = append(have, s)
			}
		}
	default:
		if c, ok := claims["client_id"].(string); ok {
			have = []string{c}
		}
	}

	for _, h := range have {
		if contains(want, h) {
			return true
		}
	}

	return false
}

func numericClaim(claims map[string]any, k string) (int64, bool) {
	f, ok := claims[k].(float64)

	return int64(f), ok
}
