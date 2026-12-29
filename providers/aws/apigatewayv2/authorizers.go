package apigatewayv2

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// Authorizer limits and defaults.
const (
	maxAuthorizerTTL     = 3600
	defaultAuthorizerTTL = 300
	maxAuthorizerURILen  = 2048
	payloadFormatV1      = "1.0"
	schemeHTTPS          = "https"
	routeAuthJWT         = "JWT"
	routeAuthCustom      = "CUSTOM"
	headerPrefix         = "$request.header."
	queryPrefix          = "$request.querystring."
)

// lambdaAuthorizerURIRe is the shape of a Lambda authorizer URI.
var lambdaAuthorizerURIRe = regexp.MustCompile(`^arn:aws[a-z-]*:apigateway:[a-z0-9-]+:lambda:path/.+$`)

// Identity source mapping expression prefixes, per protocol and authorizer type.
//
//nolint:gochecknoglobals // read-only lookup tables
var (
	httpIdentityPrefixes = []string{headerPrefix, queryPrefix, "$context.", "$stageVariables."}
	wsIdentityPrefixes   = []string{"route.request.header.", "route.request.querystring.", "context.", "stageVariables."}
	jwtIdentityPrefixes  = []string{headerPrefix, queryPrefix}
)

// routeAuthorizerTypes maps a route authorization type that needs an
// authorizer to the authorizer type it requires.
//
//nolint:gochecknoglobals // read-only lookup table
var routeAuthorizerTypes = map[string]string{routeAuthJWT: driver.AuthorizerJWT, routeAuthCustom: driver.AuthorizerRequest}

func authorizerNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "Invalid authorizer identifier specified %s", id)
}

// CreateAuthorizer creates an Authorizer on an API.
func (m *Mock) CreateAuthorizer(_ context.Context, apiID string, in *driver.CreateAuthorizerInput) (*driver.Authorizer, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.Authorizer

	editErr := m.editAPI(ad, func(ad *apiData) error {
		az := &driver.Authorizer{
			AuthorizerID: genID(), Name: in.Name, AuthorizerType: in.AuthorizerType,
			AuthorizerURI:                  in.AuthorizerURI,
			AuthorizerCredentialsArn:       in.AuthorizerCredentialsArn,
			IdentitySource:                 append([]string(nil), in.IdentitySource...),
			IdentityValidationExpression:   in.IdentityValidationExpression,
			AuthorizerResultTTLInSeconds:   copyIntPtr(in.AuthorizerResultTTLInSeconds),
			JWTConfiguration:               copyJWT(in.JWTConfiguration),
			AuthorizerPayloadFormatVersion: in.AuthorizerPayloadFormatVersion,
			EnableSimpleResponses:          copyBoolPtr(in.EnableSimpleResponses),
		}

		if err := validateAuthorizer(ad.api.ProtocolType, az); err != nil {
			return err
		}

		applyAuthorizerDefaults(ad.api.ProtocolType, az)

		ad.authorizers[az.AuthorizerID] = az
		m.autoDeploy(ad)

		out := copyAuthorizer(az)

		result = &out

		return nil
	})

	return result, editErr
}

// applyAuthorizerDefaults sets the result TTL API Gateway applies to an HTTP
// API Lambda authorizer that has an identity source and no explicit TTL.
func applyAuthorizerDefaults(protocol string, az *driver.Authorizer) {
	if protocol == driver.ProtocolHTTP && az.AuthorizerType == driver.AuthorizerRequest &&
		az.AuthorizerResultTTLInSeconds == nil && len(az.IdentitySource) > 0 {
		ttl := defaultAuthorizerTTL
		az.AuthorizerResultTTLInSeconds = &ttl
	}
}

// GetAuthorizer returns a single Authorizer.
func (m *Mock) GetAuthorizer(_ context.Context, apiID, authorizerID string) (*driver.Authorizer, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	az, ok := ad.authorizers[authorizerID]
	if !ok {
		return nil, authorizerNotFound(authorizerID)
	}

	out := copyAuthorizer(az)

	return &out, nil
}

// GetAuthorizers lists one page of an API's Authorizers, ordered by id.
func (m *Mock) GetAuthorizers(_ context.Context, apiID string, page *driver.PageInput) ([]driver.Authorizer, string, error) {
	return listPage(m, apiID, func(ad *apiData) map[string]*driver.Authorizer { return ad.authorizers }, copyAuthorizer,
		func(a, b driver.Authorizer) bool { return a.AuthorizerID < b.AuthorizerID }, page)
}

// UpdateAuthorizer applies the non-nil fields of in to a stored Authorizer.
func (m *Mock) UpdateAuthorizer(
	_ context.Context, apiID, authorizerID string, in *driver.UpdateAuthorizerInput,
) (*driver.Authorizer, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.Authorizer

	editErr := m.editAPI(ad, func(ad *apiData) error {
		az, ok := ad.authorizers[authorizerID]
		if !ok {
			return authorizerNotFound(authorizerID)
		}

		next := copyAuthorizer(az)
		setString(&next.Name, in.Name)
		setString(&next.AuthorizerType, in.AuthorizerType)
		setString(&next.AuthorizerURI, in.AuthorizerURI)
		setString(&next.AuthorizerCredentialsArn, in.AuthorizerCredentialsArn)
		setString(&next.IdentityValidationExpression, in.IdentityValidationExpression)
		setString(&next.AuthorizerPayloadFormatVersion, in.AuthorizerPayloadFormatVersion)

		if in.IdentitySource != nil {
			next.IdentitySource = append([]string(nil), in.IdentitySource...)
		}

		if in.AuthorizerResultTTLInSeconds != nil {
			next.AuthorizerResultTTLInSeconds = copyIntPtr(in.AuthorizerResultTTLInSeconds)
		}

		if in.JWTConfiguration != nil {
			next.JWTConfiguration = copyJWT(in.JWTConfiguration)
		}

		if in.EnableSimpleResponses != nil {
			next.EnableSimpleResponses = copyBoolPtr(in.EnableSimpleResponses)
		}

		if err := validateAuthorizerUpdate(ad, az, &next); err != nil {
			return err
		}

		*az = next

		m.autoDeploy(ad)

		out := copyAuthorizer(az)

		result = &out

		return nil
	})

	return result, editErr
}

// validateAuthorizerUpdate checks the authorizer an UpdateAuthorizer would
// produce. Changing the type of an authorizer that routes use is a conflict.
func validateAuthorizerUpdate(ad *apiData, cur, next *driver.Authorizer) error {
	if err := validateAuthorizer(ad.api.ProtocolType, next); err != nil {
		return err
	}

	applyAuthorizerDefaults(ad.api.ProtocolType, next)

	if next.AuthorizerType != cur.AuthorizerType && authorizerInUse(ad, cur.AuthorizerID) {
		return cerrors.Newf(cerrors.AlreadyExists,
			"Authorizer %s is used by a route and its type cannot be changed", cur.AuthorizerID)
	}

	return nil
}

// DeleteAuthorizer removes an Authorizer that no route uses.
func (m *Mock) DeleteAuthorizer(_ context.Context, apiID, authorizerID string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		if _, ok := ad.authorizers[authorizerID]; !ok {
			return authorizerNotFound(authorizerID)
		}

		if authorizerInUse(ad, authorizerID) {
			return cerrors.Newf(cerrors.AlreadyExists, "Authorizer %s is in use by a route and cannot be deleted", authorizerID)
		}

		delete(ad.authorizers, authorizerID)
		m.autoDeploy(ad)

		return nil
	})
}

// authorizerInUse reports whether any route references the authorizer.
func authorizerInUse(ad *apiData, authorizerID string) bool {
	for _, rt := range ad.routes {
		if rt.AuthorizerID == authorizerID {
			return true
		}
	}

	return false
}

// validateAuthorizer checks an authorizer against its API's protocol. HTTP APIs
// take JWT and REQUEST authorizers; WebSocket APIs take only REQUEST ones.
func validateAuthorizer(protocol string, az *driver.Authorizer) error {
	if az.Name == "" || len(az.Name) > maxNameLen {
		return badRequest("Name must be between 1 and %d characters", maxNameLen)
	}

	switch az.AuthorizerType {
	case driver.AuthorizerJWT:
		return validateJWTAuthorizer(protocol, az)
	case driver.AuthorizerRequest:
		return validateRequestAuthorizer(protocol, az)
	case "":
		return badRequest("AuthorizerType is required")
	default:
		return badRequest("Invalid authorizer type specified: %s", az.AuthorizerType)
	}
}

func validateJWTAuthorizer(protocol string, az *driver.Authorizer) error {
	if protocol != driver.ProtocolHTTP {
		return badRequest("JWT authorizers are supported only for HTTP APIs")
	}

	if az.AuthorizerURI != "" || az.AuthorizerCredentialsArn != "" || az.AuthorizerPayloadFormatVersion != "" ||
		az.EnableSimpleResponses != nil || az.AuthorizerResultTTLInSeconds != nil {
		return badRequest("AuthorizerUri, AuthorizerCredentialsArn, AuthorizerPayloadFormatVersion, " +
			"EnableSimpleResponses and AuthorizerResultTtlInSeconds are supported only for REQUEST authorizers")
	}

	if len(az.IdentitySource) != 1 || !hasAnyPrefix(az.IdentitySource[0], jwtIdentityPrefixes) {
		return badRequest("IdentitySource of a JWT authorizer must be a single header or query string expression, " +
			"for example $request.header.Authorization")
	}

	return validateJWTConfiguration(az.JWTConfiguration)
}

func validateJWTConfiguration(c *driver.JWTConfiguration) error {
	if c == nil || c.Issuer == "" || len(c.Audience) == 0 {
		return badRequest("JwtConfiguration with an Issuer and at least one Audience is required for JWT authorizers")
	}

	u, err := url.Parse(c.Issuer)
	if err != nil || u.Scheme != schemeHTTPS || u.Host == "" {
		return badRequest("Invalid JWT issuer specified: %s", c.Issuer)
	}

	for _, a := range c.Audience {
		if a == "" {
			return badRequest("JwtConfiguration audience entries must not be empty")
		}
	}

	return nil
}

func validateRequestAuthorizer(protocol string, az *driver.Authorizer) error {
	if az.JWTConfiguration != nil {
		return badRequest("JwtConfiguration is supported only for JWT authorizers")
	}

	if !lambdaAuthorizerURIRe.MatchString(az.AuthorizerURI) || len(az.AuthorizerURI) > maxAuthorizerURILen {
		return badRequest("Invalid authorizer URI specified, it must be a Lambda function invocation URI")
	}

	if az.AuthorizerCredentialsArn != "" && !strings.HasPrefix(az.AuthorizerCredentialsArn, "arn:") {
		return badRequest("Invalid authorizer credentials ARN specified: %s", az.AuthorizerCredentialsArn)
	}

	if ttl := az.AuthorizerResultTTLInSeconds; ttl != nil && (*ttl < 0 || *ttl > maxAuthorizerTTL) {
		return badRequest("AuthorizerResultTtlInSeconds must be between 0 and %d", maxAuthorizerTTL)
	}

	if err := validateIdentitySources(protocol, az.IdentitySource); err != nil {
		return err
	}

	return validateRequestFormat(protocol, az)
}

// validateIdentitySources checks every identity source against the mapping
// expression syntax of the API's protocol.
func validateIdentitySources(protocol string, sources []string) error {
	prefixes := httpIdentityPrefixes
	if protocol == driver.ProtocolWebSocket {
		prefixes = wsIdentityPrefixes
	}

	for _, src := range sources {
		if !hasAnyPrefix(src, prefixes) {
			return badRequest("Invalid identity source specified: %s", src)
		}
	}

	return nil
}

// validateRequestFormat applies the payload format rules: HTTP API Lambda
// authorizers need a 1.0 or 2.0 payload format, simple responses need 2.0, and
// WebSocket APIs take neither.
func validateRequestFormat(protocol string, az *driver.Authorizer) error {
	if protocol == driver.ProtocolWebSocket {
		if az.AuthorizerPayloadFormatVersion != "" || az.EnableSimpleResponses != nil {
			return badRequest("AuthorizerPayloadFormatVersion and EnableSimpleResponses are supported only for HTTP APIs")
		}

		return nil
	}

	switch az.AuthorizerPayloadFormatVersion {
	case "":
		return badRequest("AuthorizerPayloadFormatVersion is required for HTTP API Lambda authorizers")
	case payloadFormatV1, payloadFormatV2:
	default:
		return badRequest("Invalid authorizer payload format version specified: %s", az.AuthorizerPayloadFormatVersion)
	}

	if az.EnableSimpleResponses != nil && *az.EnableSimpleResponses && az.AuthorizerPayloadFormatVersion != payloadFormatV2 {
		return badRequest("EnableSimpleResponses requires AuthorizerPayloadFormatVersion 2.0")
	}

	return nil
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if len(s) > len(p) && strings.HasPrefix(s, p) {
			return true
		}
	}

	return false
}

// validateRouteAuthorizer checks the AuthorizerId a route references: JWT and
// CUSTOM routes need an existing authorizer of the matching type, and any other
// authorization type takes none.
func validateRouteAuthorizer(ad *apiData, authType, authorizerID string) error {
	want := routeAuthorizerTypes[authType]

	if want == "" {
		if authorizerID != "" {
			return badRequest("AuthorizerId is supported only for JWT and CUSTOM authorization types")
		}

		return nil
	}

	if authorizerID == "" {
		return badRequest("AuthorizerId is required for authorization type %s", authType)
	}

	az, ok := ad.authorizers[authorizerID]
	if !ok {
		return badRequest("Invalid authorizer identifier specified %s", authorizerID)
	}

	if az.AuthorizerType != want {
		return badRequest("Authorization type %s requires a %s authorizer", authType, want)
	}

	return nil
}

func copyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

func copyBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

func copyJWT(c *driver.JWTConfiguration) *driver.JWTConfiguration {
	if c == nil {
		return nil
	}

	return &driver.JWTConfiguration{Issuer: c.Issuer, Audience: append([]string(nil), c.Audience...)}
}

// copyAuthorizer returns a deep copy of an Authorizer.
func copyAuthorizer(a *driver.Authorizer) driver.Authorizer {
	out := *a
	out.IdentitySource = append([]string(nil), a.IdentitySource...)
	out.AuthorizerResultTTLInSeconds = copyIntPtr(a.AuthorizerResultTTLInSeconds)
	out.JWTConfiguration = copyJWT(a.JWTConfiguration)
	out.EnableSimpleResponses = copyBoolPtr(a.EnableSimpleResponses)

	return out
}
