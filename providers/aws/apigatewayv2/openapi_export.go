package apigatewayv2

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const (
	keyType       = "type"
	keyName       = "name"
	keyIn         = "in"
	keyDefault    = "default"
	keyURL        = "url"
	schemeAPIKey  = "apiKey"
	inHeader      = "header"
	typeJWT       = "jwt"
	typeRequest   = "request"
	headerAuth    = "Authorization"
	specOAS30     = "OAS30"
	outputJSON    = "JSON"
	outputYAML    = "YAML"
	openapiExport = "3.0.1"
)

// ExportAPI renders an HTTP API as an OpenAPI 3.0 document. With a stage the
// stage's deployed routes are exported, otherwise the latest configuration.
func (m *Mock) ExportAPI(_ context.Context, apiID string, in *driver.ExportInput) ([]byte, error) {
	if in.Specification != specOAS30 {
		return nil, badRequest("Invalid specification %q: OAS30 is the only supported value", in.Specification)
	}

	if in.OutputType != outputJSON && in.OutputType != outputYAML {
		return nil, badRequest("Invalid outputType %q: valid values are JSON and YAML", in.OutputType)
	}

	if in.ExportVersion != "" && in.ExportVersion != exportVersion {
		return nil, badRequest("Invalid exportVersion %q: 1.0 is the only supported value", in.ExportVersion)
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	ad.mu.RLock()
	doc, err := exportDocument(ad, in)
	ad.mu.RUnlock()

	if err != nil {
		return nil, err
	}

	if in.OutputType == outputYAML {
		return yaml.Marshal(doc)
	}

	return json.MarshalIndent(doc, "", "  ")
}

// exportSource is the routes, integrations and authorizers an export renders.
type exportSource struct {
	routes       map[string]*driver.Route
	integrations map[string]*driver.Integration
	authorizers  map[string]*driver.Authorizer
}

func exportDocument(ad *apiData, in *driver.ExportInput) (map[string]any, error) {
	if ad.api.ProtocolType != driver.ProtocolHTTP {
		return nil, badRequest("ExportApi is only supported for HTTP APIs")
	}

	src, err := sourceFor(ad, in.StageName)
	if err != nil {
		return nil, err
	}

	ext := in.IncludeExtensions
	version := orDefault(ad.api.Version, time.Unix(ad.api.CreatedDate, 0).UTC().Format(time.RFC3339))
	info := map[string]any{"title": ad.api.Name, "version": version}

	if ad.api.Description != "" {
		info["description"] = ad.api.Description
	}

	doc := map[string]any{"openapi": openapiExport, "info": info}

	if in.StageName != "" {
		doc["servers"] = exportServers(&ad.api, in.StageName)
	}

	paths, used := exportPaths(&src, ext)
	doc["paths"] = paths

	if schemes := exportSchemes(&src, used, ext); len(schemes) > 0 {
		doc["components"] = map[string]any{"securitySchemes": schemes}
	}

	if ext {
		addExportExtensions(doc, &ad.api)
	}

	return doc, nil
}

// sourceFor picks what an export renders: the live definition, or what a
// stage's deployment froze.
func sourceFor(ad *apiData, stageName string) (exportSource, error) {
	if stageName == "" {
		return exportSource{routes: ad.routes, integrations: ad.integrations, authorizers: ad.authorizers}, nil
	}

	st, ok := ad.stages[stageName]
	if !ok {
		return exportSource{}, cerrors.Newf(cerrors.NotFound, "Invalid stage name specified %s", stageName)
	}

	rec, deployed := ad.deployments[st.DeploymentID]
	if !deployed {
		return exportSource{}, nil
	}

	src := exportSource{routes: rec.Routes, integrations: rec.Integrations, authorizers: rec.Authorizers}
	if src.authorizers == nil {
		src.authorizers = ad.authorizers
	}

	return src, nil
}

func exportServers(api *driver.API, stage string) []any {
	srv := map[string]any{keyURL: api.APIEndpoint + "/{basePath}"}
	srv["variables"] = map[string]any{"basePath": map[string]any{keyDefault: stage}}

	if stage == defaultKey {
		srv = map[string]any{keyURL: api.APIEndpoint}
	}

	return []any{srv}
}

func addExportExtensions(doc map[string]any, api *driver.API) {
	doc[extExportVersion] = exportVersion

	if api.CorsConfiguration != nil {
		doc[extCors] = exportCors(api.CorsConfiguration)
	}

	if len(api.Tags) > 0 {
		tags := make([]any, 0, len(api.Tags))

		for _, k := range sortedMapKeys(api.Tags) {
			tags = append(tags, map[string]any{keyName: k, extTagValue: api.Tags[k]})
		}

		doc["tags"] = tags
	}
}

func exportCors(c *driver.Cors) map[string]any {
	out := map[string]any{}

	putList(out, "allowHeaders", c.AllowHeaders)
	putList(out, "allowMethods", c.AllowMethods)
	putList(out, "allowOrigins", c.AllowOrigins)
	putList(out, "exposeHeaders", c.ExposeHeaders)

	if c.AllowCredentials {
		out["allowCredentials"] = true
	}

	if c.MaxAge != 0 {
		out["maxAge"] = c.MaxAge
	}

	return out
}

func putList(m map[string]any, key string, list []string) {
	if len(list) > 0 {
		m[key] = list
	}
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// exportPaths renders every route as an operation and reports which
// authorizers (by id) the operations use.
func exportPaths(src *exportSource, ext bool) (paths map[string]any, used map[string]bool) {
	paths, used = map[string]any{}, map[string]bool{}

	routes := make([]*driver.Route, 0, len(src.routes))
	for _, r := range src.routes {
		routes = append(routes, r)
	}

	sort.Slice(routes, func(i, j int) bool { return routes[i].RouteKey < routes[j].RouteKey })

	for _, rt := range routes {
		path, key := exportRouteLocation(rt.RouteKey)
		item, _ := paths[path].(map[string]any)

		if item == nil {
			item = map[string]any{}
			paths[path] = item
		}

		keys := []string{key}
		if key == extAnyMethod && !ext {
			// Without extensions an ANY route can only be written as every method.
			keys = openAPIMethods
		}

		for _, k := range keys {
			item[k] = exportOperation(src, rt, path, ext, used)
		}
	}

	return paths, used
}

// exportRouteLocation maps a route key to its OpenAPI path and operation key.
func exportRouteLocation(routeKey string) (path, opKey string) {
	method, p, ok := splitRouteKey(routeKey)
	if !ok {
		return "/" + defaultKey, extAnyMethod
	}

	if method == anyMethod {
		return p, extAnyMethod
	}

	return p, strings.ToLower(method)
}

func exportOperation(src *exportSource, rt *driver.Route, path string, ext bool, used map[string]bool) map[string]any {
	op := map[string]any{
		"responses": map[string]any{keyDefault: map[string]any{"description": "Default response for " + rt.RouteKey}},
	}

	if rt.OperationName != "" {
		op["operationId"] = rt.OperationName
	}

	if params := pathParams(path); len(params) > 0 {
		op["parameters"] = params
	}

	if az, ok := src.authorizers[rt.AuthorizerID]; ok && rt.AuthorizerID != "" {
		used[az.AuthorizerID] = true

		scopes := append([]string{}, rt.AuthorizationScopes...)
		op["security"] = []any{map[string]any{az.Name: scopes}}
	} else if rt.AuthorizationType == authTypeIAM {
		used[iamSchemeKey] = true
		op["security"] = []any{map[string]any{iamSchemeKey: []string{}}}
	}

	if ext {
		if ig, ok := src.integrations[strings.TrimPrefix(rt.Target, integrationsPrefix)]; ok {
			op[extIntegration] = exportIntegration(ig)
		}
	}

	return op
}

const iamSchemeKey = "sigv4"

// pathParams lists the {variables} of a path as OpenAPI path parameters.
func pathParams(path string) []any {
	var out []any

	for _, seg := range strings.Split(path, "/") {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			name := strings.TrimSuffix(strings.Trim(seg, "{}"), "+")

			out = append(out, map[string]any{keyName: name, keyIn: "path", "required": true, "schema": map[string]any{keyType: "string"}})
		}
	}

	return out
}

func exportIntegration(ig *driver.Integration) map[string]any {
	out := map[string]any{
		keyType: strings.ToLower(ig.IntegrationType), "payloadFormatVersion": ig.PayloadFormatVersion,
	}

	putString(out, "httpMethod", ig.IntegrationMethod)
	putString(out, "uri", ig.IntegrationURI)
	putString(out, "credentials", ig.CredentialsArn)
	putString(out, "integrationSubtype", ig.IntegrationSubtype)

	if ig.ConnectionType == driver.ConnectionVpcLink {
		out["connectionType"] = driver.ConnectionVpcLink
		out["connectionId"] = ig.ConnectionID
	} else {
		out["connectionType"] = driver.ConnectionInternet
	}

	if ig.TimeoutInMillis > 0 {
		out["timeoutInMillis"] = ig.TimeoutInMillis
	}

	if len(ig.RequestParameters) > 0 {
		out["requestParameters"] = ig.RequestParameters
	}

	if ig.TLSConfig != nil {
		out["tlsConfig"] = map[string]any{"serverNameToVerify": ig.TLSConfig.ServerNameToVerify}
	}

	return out
}

func putString(m map[string]any, key, v string) {
	if v != "" {
		m[key] = v
	}
}

// exportSchemes renders the security schemes the exported operations reference.
func exportSchemes(src *exportSource, used map[string]bool, ext bool) map[string]any {
	out := map[string]any{}

	if used[iamSchemeKey] {
		scheme := map[string]any{keyType: schemeAPIKey, keyName: headerAuth, keyIn: inHeader}
		if ext {
			scheme[extAuthType] = authTypeSigv4
		}

		out[iamSchemeKey] = scheme
	}

	for id, az := range src.authorizers {
		if used[id] {
			out[az.Name] = exportAuthorizerScheme(az, ext)
		}
	}

	return out
}

func exportAuthorizerScheme(az *driver.Authorizer, ext bool) map[string]any {
	scheme := map[string]any{keyType: schemeAPIKey, keyName: headerAuth, keyIn: inHeader}
	if az.AuthorizerType == driver.AuthorizerJWT {
		scheme = map[string]any{"type": "oauth2", "flows": map[string]any{}}
	}

	if !ext {
		return scheme
	}

	x := map[string]any{"identitySource": strings.Join(az.IdentitySource, ",")}

	if az.AuthorizerType == driver.AuthorizerJWT {
		x[keyType] = typeJWT

		if jc := az.JWTConfiguration; jc != nil {
			x["jwtConfiguration"] = map[string]any{"issuer": jc.Issuer, "audience": jc.Audience}
		}
	} else {
		x[keyType] = typeRequest
		putString(x, "authorizerUri", az.AuthorizerURI)
		putString(x, "authorizerCredentials", az.AuthorizerCredentialsArn)
		putString(x, "authorizerPayloadFormatVersion", az.AuthorizerPayloadFormatVersion)

		if az.AuthorizerResultTTLInSeconds != nil {
			x["authorizerResultTtlInSeconds"] = *az.AuthorizerResultTTLInSeconds
		}

		if az.EnableSimpleResponses != nil {
			x["enableSimpleResponses"] = *az.EnableSimpleResponses
		}
	}

	scheme[extAuthorizer] = x

	return scheme
}
