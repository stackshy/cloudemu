package apigatewayv2

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// API Gateway OpenAPI extensions.
const (
	extIntegration   = "x-amazon-apigateway-integration"
	extAnyMethod     = "x-amazon-apigateway-any-method"
	extAuthorizer    = "x-amazon-apigateway-authorizer"
	extCors          = "x-amazon-apigateway-cors"
	extTagValue      = "x-amazon-apigateway-tag-value"
	extAuthType      = "x-amazon-apigateway-authtype"
	extExportVersion = "x-amazon-apigateway-importexport-version"
	exportVersion    = "1.0"
	authTypeSigv4    = "awsSigv4"

	basePathIgnore  = "ignore"
	basePathPrepend = "prepend"
	basePathSplit   = "split"

	maxImportBytes  = 6 << 20
	defaultIdentity = "$request.header.Authorization"
	wellKnownSuffix = "/.well-known/openid-configuration"
)

// openAPIMethods are the path item keys that define an operation.
//
//nolint:gochecknoglobals // immutable list of the OpenAPI operation keys
var openAPIMethods = []string{"get", "put", "post", "delete", "options", "head", "patch"}

// oasOp is one operation to become a route (and usually an integration).
type oasOp struct {
	routeKey    string
	operationID string
	integration *driver.CreateIntegrationInput
	scheme      string // security scheme name, "" when none
	scopes      []string
}

// oasAuthorizer is a security scheme that carries an authorizer.
type oasAuthorizer struct {
	name string
	in   driver.CreateAuthorizerInput
	iam  bool
}

// oasDef is a parsed OpenAPI definition ready to apply to an API.
type oasDef struct {
	title, description, version string
	cors                        *driver.Cors
	tags                        map[string]string
	authorizers                 []oasAuthorizer
	ops                         []oasOp
	warnings, info              []string
}

// ImportAPI creates an HTTP API from an OpenAPI 3.0 definition.
func (m *Mock) ImportAPI(ctx context.Context, body string, opts driver.ImportOptions) (*driver.ImportResult, error) {
	def, err := parseDefinition(body, opts)
	if err != nil {
		return nil, err
	}

	api, err := m.CreateAPI(ctx, &driver.CreateAPIInput{
		Name: def.title, ProtocolType: driver.ProtocolHTTP, Description: def.description,
		Version: def.version, CorsConfiguration: def.cors, Tags: def.tags,
	})
	if err != nil {
		return nil, err
	}

	if err := m.applyDefinition(ctx, api.APIID, def); err != nil {
		_ = m.DeleteAPI(ctx, api.APIID)

		return nil, err
	}

	return &driver.ImportResult{API: api, Warnings: def.warnings, ImportInfo: def.info}, nil
}

// ReimportAPI replaces an HTTP API's routes, integrations and authorizers (and
// its CORS, name, description and version) with an OpenAPI definition. Stages
// and deployments are kept. A failed reimport leaves the API unchanged.
func (m *Mock) ReimportAPI(ctx context.Context, apiID, body string, opts driver.ImportOptions) (*driver.ImportResult, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	if ad.api.ProtocolType != driver.ProtocolHTTP {
		return nil, badRequest("ReimportApi is only supported for HTTP APIs")
	}

	def, err := parseDefinition(body, opts)
	if err != nil {
		return nil, err
	}

	ad.mu.Lock()
	saved := saveTree(ad)
	clearDefinition(ad)
	ad.holdDeploy = true
	ad.mu.Unlock()

	err = m.applyDefinition(ctx, apiID, def)

	var api *driver.API
	if err == nil {
		api, err = overwriteAPIFields(ad, def)
	}

	ad.mu.Lock()
	defer ad.mu.Unlock()

	ad.holdDeploy = false

	if err != nil {
		restoreTree(ad, &saved)

		return nil, err
	}

	m.autoDeploy(ad)

	return &driver.ImportResult{API: api, Warnings: def.warnings, ImportInfo: def.info}, nil
}

// overwriteAPIFields replaces the name, description, version and CORS of an
// API with the definition's; an absent CORS block clears the stored one.
func overwriteAPIFields(ad *apiData, def *oasDef) (*driver.API, error) {
	ad.mu.Lock()
	defer ad.mu.Unlock()

	next := ad.api
	next.Name, next.Description, next.Version = def.title, def.description, def.version
	next.CorsConfiguration = copyCors(def.cors)

	if err := validateAPIFields(&next); err != nil {
		return nil, err
	}

	ad.api = next
	out := copyAPI(&next)

	return &out, nil
}

// treeCopy is the definition state a reimport can roll back.
type treeCopy struct {
	routes       map[string]*driver.Route
	integrations map[string]*driver.Integration
	authorizers  map[string]*driver.Authorizer
	routeResps   map[string]map[string]*driver.RouteResponse
	intResps     map[string]map[string]*driver.IntegrationResponse
	api          driver.API
}

func saveTree(ad *apiData) treeCopy {
	return treeCopy{
		routes: ad.routes, integrations: ad.integrations, authorizers: ad.authorizers,
		routeResps: ad.routeResps, intResps: ad.integrationResps, api: copyAPI(&ad.api),
	}
}

func restoreTree(ad *apiData, t *treeCopy) {
	ad.routes, ad.integrations, ad.authorizers = t.routes, t.integrations, t.authorizers
	ad.routeResps, ad.integrationResps, ad.api = t.routeResps, t.intResps, t.api
}

func clearDefinition(ad *apiData) {
	ad.routes = map[string]*driver.Route{}
	ad.integrations = map[string]*driver.Integration{}
	ad.authorizers = map[string]*driver.Authorizer{}
	ad.routeResps = map[string]map[string]*driver.RouteResponse{}
	ad.integrationResps = map[string]map[string]*driver.IntegrationResponse{}
}

// applyDefinition creates the authorizers, integrations and routes of def on an
// API and fails the whole import on the first rejection.
func (m *Mock) applyDefinition(ctx context.Context, apiID string, def *oasDef) error {
	authIDs := map[string]*driver.Authorizer{}

	for i := range def.authorizers {
		oa := &def.authorizers[i]
		if oa.iam {
			continue
		}

		az, err := m.CreateAuthorizer(ctx, apiID, &oa.in)
		if err != nil {
			return err
		}

		authIDs[oa.name] = az
	}

	for i := range def.ops {
		if err := m.applyOp(ctx, apiID, &def.ops[i], authIDs, def); err != nil {
			return err
		}
	}

	return nil
}

func (m *Mock) applyOp(ctx context.Context, apiID string, op *oasOp, auths map[string]*driver.Authorizer, def *oasDef) error {
	in := &driver.CreateRouteInput{RouteKey: op.routeKey, OperationName: op.operationID}

	if op.integration != nil {
		ig, err := m.CreateIntegration(ctx, apiID, op.integration)
		if err != nil {
			return err
		}

		in.Target = integrationsPrefix + ig.IntegrationID
	}

	switch az, ok := auths[op.scheme]; {
	case op.scheme == "":
	case ok:
		in.AuthorizerID, in.AuthorizationScopes = az.AuthorizerID, op.scopes
		in.AuthorizationType = routeAuthCustom

		if az.AuthorizerType == driver.AuthorizerJWT {
			in.AuthorizationType = routeAuthJWT
		}
	case schemeIsIAM(def, op.scheme):
		in.AuthorizationType = authTypeIAM
	}

	_, err := m.CreateRoute(ctx, apiID, in)

	return err
}

func schemeIsIAM(def *oasDef, name string) bool {
	for i := range def.authorizers {
		if def.authorizers[i].name == name {
			return def.authorizers[i].iam
		}
	}

	return false
}

// parseDefinition decodes and interprets an OpenAPI 3.0 document.
func parseDefinition(body string, opts driver.ImportOptions) (*oasDef, error) {
	mode, err := checkBasePathMode(opts.BasePath)
	if err != nil {
		return nil, err
	}

	doc, err := decodeOpenAPI(body)
	if err != nil {
		return nil, err
	}

	info, _ := doc["info"].(map[string]any)
	def := &oasDef{tags: map[string]string{}}
	def.title, _ = info["title"].(string)
	def.description, _ = info["description"].(string)
	def.version, _ = info["version"].(string)

	if def.title == "" {
		return nil, badRequest("Failed to parse the API definition: info.title is required")
	}

	def.cors = parseCors(doc)
	def.parseTags(doc)

	if err := def.parseAuthorizers(doc); err != nil {
		return nil, err
	}

	if err := def.parseOperations(doc, pathPrefix(doc, mode)); err != nil {
		return nil, err
	}

	if opts.FailOnWarnings && len(def.warnings) > 0 {
		return nil, badRequest("Warnings found during import:\n\t%s", strings.Join(def.warnings, "\n\t"))
	}

	return def, nil
}

// checkBasePathMode defaults and validates the basepath import option.
func checkBasePathMode(mode string) (string, error) {
	switch mode {
	case "":
		return basePathIgnore, nil
	case basePathIgnore, basePathPrepend, basePathSplit:
		return mode, nil
	}

	return "", badRequest("Invalid basepath specified: %s. Valid values are ignore, prepend and split", mode)
}

// decodeOpenAPI decodes the document and requires OpenAPI 3.x.
func decodeOpenAPI(body string) (map[string]any, error) {
	doc, err := decodeDocument(body)
	if err != nil {
		return nil, err
	}

	version, _ := doc["openapi"].(string)
	if _, swagger := doc["swagger"]; swagger || !strings.HasPrefix(version, "3.") {
		return nil, badRequest("Failed to parse the API definition: only OpenAPI 3.0 is supported for HTTP APIs")
	}

	return doc, nil
}

func decodeDocument(body string) (map[string]any, error) {
	if body == "" || len(body) > maxImportBytes {
		return nil, badRequest("Failed to parse the API definition: body is empty or too large")
	}

	doc := map[string]any{}
	if err := json.Unmarshal([]byte(body), &doc); err == nil {
		return doc, nil
	}

	doc = map[string]any{}
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil {
		return nil, badRequest("Failed to parse the API definition: not valid JSON or YAML")
	}

	return doc, nil
}

func parseCors(doc map[string]any) *driver.Cors {
	raw, ok := doc[extCors].(map[string]any)
	if !ok {
		return nil
	}

	c := &driver.Cors{
		AllowHeaders: stringList(raw["allowHeaders"]), AllowMethods: stringList(raw["allowMethods"]),
		AllowOrigins: stringList(raw["allowOrigins"]), ExposeHeaders: stringList(raw["exposeHeaders"]),
	}
	c.AllowCredentials, _ = raw["allowCredentials"].(bool)
	c.MaxAge = toInt(raw["maxAge"])

	return c
}

func (d *oasDef) parseTags(doc map[string]any) {
	list, _ := doc["tags"].([]any)

	for _, t := range list {
		tm, _ := t.(map[string]any)
		name, _ := tm["name"].(string)

		if val, ok := tm[extTagValue].(string); ok && name != "" {
			d.tags[name] = val
		}
	}
}

// pathPrefix is the base path of the document's first server, shaped by the
// basepath mode: ignored, prepended whole, or prepended without its first segment.
func pathPrefix(doc map[string]any, mode string) string {
	servers, _ := doc["servers"].([]any)
	if len(servers) == 0 || mode == basePathIgnore {
		return ""
	}

	srv, _ := servers[0].(map[string]any)
	raw, _ := srv["url"].(string)

	if vars, ok := srv["variables"].(map[string]any); ok {
		if bp, ok := vars["basePath"].(map[string]any); ok {
			if def, ok := bp["default"].(string); ok {
				raw = "/" + strings.TrimPrefix(def, "/")
			}
		}
	}

	if u, err := url.Parse(raw); err == nil {
		raw = u.Path
	}

	base := strings.Trim(raw, "/")
	if mode == basePathSplit {
		_, base, _ = strings.Cut(base, "/")
	}

	if base == "" {
		return ""
	}

	return "/" + base
}

func (d *oasDef) parseAuthorizers(doc map[string]any) error {
	comps, _ := doc["components"].(map[string]any)
	schemes, _ := comps["securitySchemes"].(map[string]any)

	for _, name := range sortedKeys(schemes) {
		sc, _ := schemes[name].(map[string]any)

		if sc[extAuthType] == authTypeSigv4 {
			d.authorizers = append(d.authorizers, oasAuthorizer{name: name, iam: true})
			continue
		}

		ext, ok := sc[extAuthorizer].(map[string]any)
		if !ok {
			continue
		}

		in, err := authorizerFromExtension(name, sc, ext)
		if err != nil {
			return err
		}

		d.authorizers = append(d.authorizers, oasAuthorizer{name: name, in: in})
	}

	return nil
}

func authorizerFromExtension(name string, scheme, ext map[string]any) (driver.CreateAuthorizerInput, error) {
	in := driver.CreateAuthorizerInput{Name: name, IdentitySource: splitIdentity(ext["identitySource"])}

	switch strings.ToLower(asString(ext["type"])) {
	case typeJWT:
		in.AuthorizerType = driver.AuthorizerJWT
		jc, _ := ext["jwtConfiguration"].(map[string]any)
		in.JWTConfiguration = &driver.JWTConfiguration{Issuer: asString(jc["issuer"]), Audience: stringList(jc["audience"])}

		if in.JWTConfiguration.Issuer == "" {
			in.JWTConfiguration.Issuer = strings.TrimSuffix(asString(scheme["openIdConnectUrl"]), wellKnownSuffix)
		}
	case typeRequest:
		in.AuthorizerType = driver.AuthorizerRequest
		in.AuthorizerURI = asString(ext["authorizerUri"])
		in.AuthorizerCredentialsArn = asString(ext["authorizerCredentials"])
		in.AuthorizerPayloadFormatVersion = orDefault(asString(ext["authorizerPayloadFormatVersion"]), payloadFormatV2)

		if v, ok := ext["authorizerResultTtlInSeconds"]; ok {
			ttl := toInt(v)
			in.AuthorizerResultTTLInSeconds = &ttl
		}

		if v, ok := ext["enableSimpleResponses"].(bool); ok {
			in.EnableSimpleResponses = &v
		}
	default:
		return in, badRequest("Unsupported authorizer type %q for security scheme %s", asString(ext["type"]), name)
	}

	if len(in.IdentitySource) == 0 {
		in.IdentitySource = []string{defaultIdentity}
	}

	return in, nil
}

func splitIdentity(v any) []string {
	s, ok := v.(string)
	if !ok {
		return stringList(v)
	}

	var out []string

	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}

	return out
}

func (d *oasDef) parseOperations(doc map[string]any, prefix string) error {
	paths, _ := doc["paths"].(map[string]any)
	topSecurity := doc["security"]

	for _, path := range sortedKeys(paths) {
		item, _ := paths[path].(map[string]any)

		for _, method := range append(append([]string{}, openAPIMethods...), extAnyMethod) {
			opRaw, ok := item[method].(map[string]any)
			if !ok {
				continue
			}

			op, err := d.buildOp(path, prefix, method, opRaw, topSecurity)
			if err != nil {
				return err
			}

			d.ops = append(d.ops, op)
		}
	}

	return nil
}

func (d *oasDef) buildOp(path, prefix, method string, raw map[string]any, topSecurity any) (oasOp, error) {
	op := oasOp{operationID: asString(raw["operationId"])}

	if path == "/"+defaultKey && method == extAnyMethod {
		op.routeKey = defaultKey
	} else {
		verb := strings.ToUpper(method)
		if method == extAnyMethod {
			verb = anyMethod
		}

		op.routeKey = verb + " " + prefix + path
	}

	if _, has := raw["requestBody"]; has {
		d.info = append(d.info, "requestBody is ignored for "+op.routeKey+": HTTP APIs do not support request validation")
	}

	if ig, ok := raw[extIntegration].(map[string]any); ok {
		op.integration = d.integrationFrom(op.routeKey, ig)
	}

	sec, present := raw["security"]
	if !present {
		sec = topSecurity
	}

	scheme, scopes, err := securityOf(sec)
	if err != nil {
		return op, badRequest("%s: %s", op.routeKey, err.Error())
	}

	op.scheme, op.scopes = scheme, scopes

	return op, nil
}

// securityOf returns the single scheme an operation requires.
func securityOf(sec any) (scheme string, scopes []string, err error) {
	reqs, _ := sec.([]any)

	for _, r := range reqs {
		rm, _ := r.(map[string]any)

		for name, sc := range rm {
			if scheme != "" {
				return "", nil, errMultipleSecurity
			}

			scheme, scopes = name, stringList(sc)
		}
	}

	return scheme, scopes, nil
}

var errMultipleSecurity = cerrors.New(cerrors.InvalidArgument,
	"Each operation can have only one of IAM authorization, a Lambda authorizer, or a JWT authorizer")

// integrationFrom maps an x-amazon-apigateway-integration object. Unsupported
// types are dropped with a warning.
func (d *oasDef) integrationFrom(routeKey string, raw map[string]any) *driver.CreateIntegrationInput {
	var typ string

	switch strings.ToLower(asString(raw["type"])) {
	case "aws_proxy":
		typ = driver.IntegrationAWSProxy
	case "http_proxy":
		typ = driver.IntegrationHTTPProxy
	default:
		d.warnings = append(d.warnings, "Integration type "+asString(raw["type"])+" of "+routeKey+" is not supported for HTTP APIs")
		return nil
	}

	in := &driver.CreateIntegrationInput{
		IntegrationType: typ, IntegrationURI: asString(raw["uri"]), IntegrationMethod: asString(raw["httpMethod"]),
		ConnectionType: strings.ToUpper(asString(raw["connectionType"])), ConnectionID: asString(raw["connectionId"]),
		PayloadFormatVersion: asString(raw["payloadFormatVersion"]), CredentialsArn: asString(raw["credentials"]),
		TimeoutInMillis: toInt(raw["timeoutInMillis"]),
	}

	if in.PayloadFormatVersion == "" {
		in.PayloadFormatVersion = defaultPayloadFormat

		d.warnings = append(d.warnings, "payloadFormatVersion is required for "+routeKey+"; defaulting to 1.0")
	}

	if rp, ok := raw["requestParameters"].(map[string]any); ok {
		in.RequestParameters = map[string]string{}
		for k, v := range rp {
			in.RequestParameters[k] = asString(v)
		}
	}

	if tc, ok := raw["tlsConfig"].(map[string]any); ok {
		in.TLSConfig = &driver.TLSConfig{ServerNameToVerify: asString(tc["serverNameToVerify"])}
	}

	return in
}

func asString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case nil:
		return ""
	default:
		return ""
	}
}

func stringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))

	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}

	return out
}

func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}

	return 0
}
