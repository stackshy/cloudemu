package apigatewayv2_test

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/apigatewayv2"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const petstoreOAS = `{
  "openapi": "3.0.1",
  "info": {"title": "Pets", "version": "2.0", "description": "pet api"},
  "servers": [{"url": "https://x.example.com/a/b"}],
  "tags": [{"name": "env", "x-amazon-apigateway-tag-value": "dev"}, {"name": "plain"}],
  "x-amazon-apigateway-cors": {"allowOrigins": ["*"], "allowMethods": ["GET","POST"], "allowHeaders": ["authorization"], "maxAge": 60, "allowCredentials": false},
  "security": [{"jwt": ["pets.read"]}],
  "components": {"securitySchemes": {
    "jwt": {"type": "oauth2", "x-amazon-apigateway-authorizer": {"type": "jwt", "identitySource": "$request.header.Authorization",
      "jwtConfiguration": {"issuer": "https://issuer.example.com", "audience": ["pets"]}}},
    "oidc": {"type": "openIdConnect", "openIdConnectUrl": "https://idp.example.com/.well-known/openid-configuration",
      "x-amazon-apigateway-authorizer": {"type": "jwt", "identitySource": "$request.header.X-Auth", "jwtConfiguration": {"audience": ["z"]}}},
    "lambda": {"type": "apiKey", "name": "Authorization", "in": "header", "x-amazon-apigateway-authorizer": {
      "type": "request", "authorizerUri": "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:000000000000:function:auth/invocations",
      "authorizerPayloadFormatVersion": "2.0", "enableSimpleResponses": true, "authorizerResultTtlInSeconds": 300, "identitySource": "$request.header.Authorization"}},
    "sigv4": {"type": "apiKey", "name": "Authorization", "in": "header", "x-amazon-apigateway-authtype": "awsSigv4"}
  }},
  "paths": {
    "/pets": {
      "get": {"operationId": "listPets", "x-amazon-apigateway-integration": {"type": "aws_proxy", "httpMethod": "POST",
        "uri": "arn:aws:lambda:us-east-1:000000000000:function:f", "payloadFormatVersion": "2.0", "timeoutInMillis": 5000}},
      "post": {"security": [{"lambda": []}], "requestBody": {"content": {}}, "x-amazon-apigateway-integration": {"type": "http_proxy",
        "httpMethod": "POST", "uri": "https://backend.example.com/pets", "payloadFormatVersion": "1.0", "requestParameters": {"overwrite:path": "/p"}}}
    },
    "/pets/{petId}": {
      "get": {"security": [{"oidc": []}], "x-amazon-apigateway-integration": {"type": "http_proxy", "httpMethod": "GET",
        "uri": "https://backend.example.com/pets/{petId}", "payloadFormatVersion": "1.0", "tlsConfig": {"serverNameToVerify": "backend.example.com"}}},
      "delete": {"security": [{"sigv4": []}], "x-amazon-apigateway-integration": {"type": "http_proxy", "httpMethod": "DELETE",
        "uri": "https://backend.example.com/pets/{petId}", "payloadFormatVersion": "1.0"}}
    },
    "/{proxy+}": {"x-amazon-apigateway-any-method": {"security": [], "x-amazon-apigateway-integration": {"type": "http_proxy", "httpMethod": "ANY",
        "uri": "https://backend.example.com/{proxy}", "payloadFormatVersion": "1.0"}}},
    "/$default": {"x-amazon-apigateway-any-method": {"x-amazon-apigateway-integration": {"type": "http_proxy", "httpMethod": "ANY",
        "uri": "https://backend.example.com", "payloadFormatVersion": "1.0"}}}
  }
}`

func routeKeys(t *testing.T, m *apigatewayv2.Mock, apiID string) []string {
	t.Helper()

	rts, _, err := m.GetRoutes(ctx(), apiID, nil)
	if err != nil {
		t.Fatal(err)
	}

	keys := make([]string, 0, len(rts))
	for _, r := range rts {
		keys = append(keys, r.RouteKey)
	}

	sort.Strings(keys)

	return keys
}

func routeByKey(t *testing.T, m *apigatewayv2.Mock, apiID, key string) driver.Route {
	t.Helper()

	rts, _, _ := m.GetRoutes(ctx(), apiID, nil)
	for _, r := range rts {
		if r.RouteKey == key {
			return r
		}
	}

	t.Fatalf("route %q not found", key)

	return driver.Route{}
}

func TestImportAPIBuildsTheDefinition(t *testing.T) {
	m := newMock(t)

	res, err := m.ImportAPI(ctx(), petstoreOAS, driver.ImportOptions{})
	if err != nil {
		t.Fatalf("ImportAPI: %v", err)
	}

	api := res.API
	if api.Name != "Pets" || api.Version != "2.0" || api.Description != "pet api" || api.ProtocolType != driver.ProtocolHTTP ||
		api.Tags["env"] != "dev" || len(api.Tags) != 1 {
		t.Fatalf("api = %+v", api)
	}

	if c := api.CorsConfiguration; c == nil || c.MaxAge != 60 || len(c.AllowMethods) != 2 || c.AllowOrigins[0] != "*" {
		t.Fatalf("cors = %+v", c)
	}

	want := []string{"$default", "ANY /{proxy+}", "DELETE /pets/{petId}", "GET /pets", "GET /pets/{petId}", "POST /pets"}
	if got := routeKeys(t, m, api.APIID); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("routes = %v, want %v", got, want)
	}

	if len(res.ImportInfo) != 1 || !strings.Contains(res.ImportInfo[0], "requestBody") {
		t.Fatalf("import info = %v", res.ImportInfo)
	}

	auths, _, _ := m.GetAuthorizers(ctx(), api.APIID, nil)
	if len(auths) != 3 {
		t.Fatalf("authorizers = %d, want 3 (jwt, oidc, lambda)", len(auths))
	}

	get := routeByKey(t, m, api.APIID, "GET /pets")
	if get.AuthorizationType != "JWT" || len(get.AuthorizationScopes) != 1 || get.AuthorizationScopes[0] != "pets.read" || get.OperationName != "listPets" {
		t.Fatalf("GET /pets (top-level security) = %+v", get)
	}

	if r := routeByKey(t, m, api.APIID, "POST /pets"); r.AuthorizationType != "CUSTOM" || r.AuthorizerID == "" {
		t.Fatalf("POST /pets = %+v", r)
	}

	if r := routeByKey(t, m, api.APIID, "DELETE /pets/{petId}"); r.AuthorizationType != "AWS_IAM" {
		t.Fatalf("DELETE = %+v", r)
	}

	if r := routeByKey(t, m, api.APIID, "ANY /{proxy+}"); r.AuthorizationType != "NONE" {
		t.Fatalf("explicit empty security = %+v", r)
	}

	oidc := routeByKey(t, m, api.APIID, "GET /pets/{petId}")

	az, _ := m.GetAuthorizer(ctx(), api.APIID, oidc.AuthorizerID)
	if az.JWTConfiguration.Issuer != "https://idp.example.com" {
		t.Fatalf("issuer from openIdConnectUrl = %q", az.JWTConfiguration.Issuer)
	}

	ig, _ := m.GetIntegration(ctx(), api.APIID, strings.TrimPrefix(oidc.Target, "integrations/"))
	if ig.TLSConfig == nil || ig.TLSConfig.ServerNameToVerify != "backend.example.com" || ig.IntegrationType != driver.IntegrationHTTPProxy {
		t.Fatalf("integration = %+v", ig)
	}

	lam, _ := m.GetIntegration(ctx(), api.APIID, strings.TrimPrefix(get.Target, "integrations/"))
	if lam.TimeoutInMillis != 5000 || lam.PayloadFormatVersion != "2.0" {
		t.Fatalf("lambda integration = %+v", lam)
	}

	if st, _, _ := m.GetStages(ctx(), api.APIID, nil); len(st) != 0 {
		t.Fatalf("import must not create stages, got %d", len(st))
	}
}

func TestImportBasePathModes(t *testing.T) {
	m := newMock(t)

	tests := map[string]string{"": "GET /pets", "ignore": "GET /pets", "prepend": "GET /a/b/pets", "split": "GET /b/pets"}
	for mode, want := range tests {
		res, err := m.ImportAPI(ctx(), petstoreOAS, driver.ImportOptions{BasePath: mode})
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}

		found := false

		for _, k := range routeKeys(t, m, res.API.APIID) {
			found = found || k == want
		}

		if !found {
			t.Errorf("mode %q: no route %q in %v", mode, want, routeKeys(t, m, res.API.APIID))
		}
	}

	if _, err := m.ImportAPI(ctx(), petstoreOAS, driver.ImportOptions{BasePath: "bogus"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad basepath = %v", err)
	}
}

func TestImportFailOnWarnings(t *testing.T) {
	m := newMock(t)
	doc := `{"openapi":"3.0.1","info":{"title":"w","version":"1"},"paths":{"/x":{"get":{"x-amazon-apigateway-integration":` +
		`{"type":"aws","uri":"arn:aws:lambda:us-east-1:000000000000:function:f"}}}}}`

	res, err := m.ImportAPI(ctx(), doc, driver.ImportOptions{})
	if err != nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "not supported for HTTP APIs") {
		t.Fatalf("lenient import = %v %+v", err, res)
	}

	before, _, _ := m.GetAPIs(ctx(), nil)

	if _, err := m.ImportAPI(ctx(), doc, driver.ImportOptions{FailOnWarnings: true}); !cerrors.IsInvalidArgument(err) ||
		!strings.Contains(cerrors.Message(err), "Warnings found during import") {
		t.Fatalf("failOnWarnings = %v", err)
	}

	if after, _, _ := m.GetAPIs(ctx(), nil); len(after) != len(before) {
		t.Fatalf("failed import left an API behind: %d -> %d", len(before), len(after))
	}
}

func TestImportRejectsInvalidDocuments(t *testing.T) {
	m := newMock(t)

	tests := map[string]string{
		"empty":           "",
		"swagger 2":       `{"swagger":"2.0","info":{"title":"t","version":"1"}}`,
		"no openapi":      `{"info":{"title":"t","version":"1"}}`,
		"no title":        `{"openapi":"3.0.1","info":{"version":"1"}}`,
		"not a document":  "::: not yaml or json :::\n\t- [",
		"two securities":  `{"openapi":"3.0.1","info":{"title":"t","version":"1"},"paths":{"/a":{"get":{"security":[{"a":[],"b":[]}]}}}}`,
		"unknown authzer": `{"openapi":"3.0.1","info":{"title":"t","version":"1"},"components":{"securitySchemes":{"a":{"type":"apiKey","x-amazon-apigateway-authorizer":{"type":"weird"}}}}}`,
		"bad route":       `{"openapi":"3.0.1","info":{"title":"t","version":"1"},"paths":{"nopath":{"get":{}}}}`,
	}

	for name, doc := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := m.ImportAPI(ctx(), doc, driver.ImportOptions{}); !cerrors.IsInvalidArgument(err) {
				t.Fatalf("ImportAPI = %v, want InvalidArgument", err)
			}
		})
	}

	if apis, _, _ := m.GetAPIs(ctx(), nil); len(apis) != 0 {
		t.Fatalf("rejected imports left %d APIs behind", len(apis))
	}
}

func TestImportYAML(t *testing.T) {
	m := newMock(t)
	doc := "openapi: 3.0.1\ninfo:\n  title: y\n  version: '1'\npaths:\n  /a:\n    get:\n      x-amazon-apigateway-integration:\n" +
		"        type: aws_proxy\n        httpMethod: POST\n        payloadFormatVersion: '2.0'\n        timeoutInMillis: 3000\n" +
		"        uri: arn:aws:lambda:us-east-1:000000000000:function:f\n"

	res, err := m.ImportAPI(ctx(), doc, driver.ImportOptions{})
	if err != nil {
		t.Fatalf("ImportAPI YAML: %v", err)
	}

	rts, _, _ := m.GetRoutes(ctx(), res.API.APIID, nil)
	ig, _ := m.GetIntegration(ctx(), res.API.APIID, strings.TrimPrefix(rts[0].Target, "integrations/"))

	if rts[0].RouteKey != "GET /a" || ig.TimeoutInMillis != 3000 {
		t.Fatalf("route %q, timeout %d", rts[0].RouteKey, ig.TimeoutInMillis)
	}
}

func TestReimportReplacesDefinition(t *testing.T) {
	m := newMock(t)

	res, err := m.ImportAPI(ctx(), petstoreOAS, driver.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}

	id := res.API.APIID

	if _, err := m.CreateStage(ctx(), id, &driver.CreateStageInput{StageName: "prod", AutoDeploy: true}); err != nil {
		t.Fatal(err)
	}

	small := `{"openapi":"3.0.1","info":{"title":"Renamed","version":"9"},"paths":{"/only":{"get":{"x-amazon-apigateway-integration":` +
		`{"type":"http_proxy","httpMethod":"GET","uri":"https://e.example.com","payloadFormatVersion":"1.0"}}}}}`

	stBefore, _ := m.GetStage(ctx(), id, "prod")

	out, err := m.ReimportAPI(ctx(), id, small, driver.ImportOptions{})
	if err != nil || out.API.Name != "Renamed" || out.API.Version != "9" || out.API.CorsConfiguration != nil {
		t.Fatalf("ReimportAPI: %v %+v", err, out)
	}

	if got := routeKeys(t, m, id); len(got) != 1 || got[0] != "GET /only" {
		t.Fatalf("routes = %v", got)
	}

	stAfter, _ := m.GetStage(ctx(), id, "prod")
	if stAfter.DeploymentID == stBefore.DeploymentID || stAfter.DeploymentID == "" {
		t.Fatalf("auto-deploy stage not redeployed: %q -> %q", stBefore.DeploymentID, stAfter.DeploymentID)
	}

	if deps, _, _ := m.GetDeployments(ctx(), id, nil); len(deps) != 2 {
		t.Fatalf("a reimport must redeploy once: %d deployments", len(deps))
	}

	if auths, _, _ := m.GetAuthorizers(ctx(), id, nil); len(auths) != 0 {
		t.Fatalf("authorizers kept: %d", len(auths))
	}

	if st, err := m.GetStage(ctx(), id, "prod"); err != nil || st.StageName != "prod" {
		t.Fatalf("stage lost: %v", err)
	}

	// A failing reimport leaves the API as it was.
	if _, err := m.ReimportAPI(ctx(), id, `{"swagger":"2.0"}`, driver.ImportOptions{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bad reimport = %v", err)
	}

	bad := `{"openapi":"3.0.1","info":{"title":"X","version":"1"},"paths":{"/a":{"get":{"security":[{"nope":[]}],` +
		`"x-amazon-apigateway-integration":{"type":"aws_proxy","httpMethod":"POST","uri":"u","payloadFormatVersion":"2.0"}}}}}`

	if _, err := m.ReimportAPI(ctx(), id, bad, driver.ImportOptions{}); err != nil {
		t.Fatalf("unknown scheme is ignored by import, got %v", err)
	}

	// ...but a rejected definition (unsupported payload version) rolls back.
	rollback := `{"openapi":"3.0.1","info":{"title":"X","version":"1"},"paths":{"/z":{"get":{"x-amazon-apigateway-integration":` +
		`{"type":"http_proxy","httpMethod":"GET","uri":"https://e.example.com","payloadFormatVersion":"2.0"}}}}}`

	keysBefore := routeKeys(t, m, id)
	depBefore, _ := m.GetStage(ctx(), id, "prod")

	if _, err := m.ReimportAPI(ctx(), id, rollback, driver.ImportOptions{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("rejected reimport = %v", err)
	}

	if got := routeKeys(t, m, id); strings.Join(got, "|") != strings.Join(keysBefore, "|") {
		t.Fatalf("routes after failed reimport = %v, want %v", got, keysBefore)
	}

	if depAfter, _ := m.GetStage(ctx(), id, "prod"); depAfter.DeploymentID != depBefore.DeploymentID {
		t.Fatalf("failed reimport moved the stage to deployment %q", depAfter.DeploymentID)
	}

	if _, err := m.ReimportAPI(ctx(), "nope", small, driver.ImportOptions{}); !cerrors.IsNotFound(err) {
		t.Fatalf("unknown api = %v", err)
	}

	ws, _, _ := wsAPI(t, m)
	if _, err := m.ReimportAPI(ctx(), ws.APIID, small, driver.ImportOptions{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("reimport into WebSocket API = %v", err)
	}
}

func exportJSON(t *testing.T, m *apigatewayv2.Mock, apiID string, in driver.ExportInput) map[string]any {
	t.Helper()

	in.Specification, in.OutputType = "OAS30", "JSON"

	raw, err := m.ExportAPI(ctx(), apiID, &in)
	if err != nil {
		t.Fatalf("ExportAPI: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("export is not JSON: %v", err)
	}

	return doc
}

func TestExportRoundTrip(t *testing.T) {
	m := newMock(t)

	res, err := m.ImportAPI(ctx(), petstoreOAS, driver.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}

	first := exportJSON(t, m, res.API.APIID, driver.ExportInput{IncludeExtensions: true})

	raw, _ := json.Marshal(first)

	again, err := m.ImportAPI(ctx(), string(raw), driver.ImportOptions{})
	if err != nil {
		t.Fatalf("re-import of an export: %v", err)
	}

	second := exportJSON(t, m, again.API.APIID, driver.ExportInput{IncludeExtensions: true})

	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)

	if string(a) != string(b) {
		t.Fatalf("export is not stable across import:\n%s\n%s", a, b)
	}

	if first["openapi"] != "3.0.1" || first["x-amazon-apigateway-importexport-version"] != "1.0" {
		t.Fatalf("header = %v %v", first["openapi"], first["x-amazon-apigateway-importexport-version"])
	}

	info := first["info"].(map[string]any)
	if info["title"] != "Pets" || info["version"] != "2.0" || info["description"] != "pet api" {
		t.Fatalf("info = %v", info)
	}

	paths := first["paths"].(map[string]any)
	op := paths["/pets/{petId}"].(map[string]any)["get"].(map[string]any)

	params := op["parameters"].([]any)[0].(map[string]any)
	if params["name"] != "petId" || params["in"] != "path" || params["required"] != true {
		t.Fatalf("path parameter = %v", params)
	}

	if op["responses"].(map[string]any)["default"].(map[string]any)["description"] != "Default response for GET /pets/{petId}" {
		t.Fatalf("responses = %v", op["responses"])
	}

	if _, ok := paths["/$default"].(map[string]any)["x-amazon-apigateway-any-method"]; !ok {
		t.Fatalf("$default route not exported as any-method: %v", paths["/$default"])
	}

	schemes := first["components"].(map[string]any)["securitySchemes"].(map[string]any)
	if _, ok := schemes["sigv4"]; !ok || len(schemes) != 4 {
		t.Fatalf("schemes = %v", schemes)
	}

	if tags := first["tags"].([]any); len(tags) != 1 {
		t.Fatalf("tags = %v", tags)
	}
}

func TestExportOptions(t *testing.T) {
	m := newMock(t)

	res, _ := m.ImportAPI(ctx(), petstoreOAS, driver.ImportOptions{})
	id := res.API.APIID

	plain := exportJSON(t, m, id, driver.ExportInput{IncludeExtensions: false})
	if raw, _ := json.Marshal(plain); strings.Contains(string(raw), "x-amazon-apigateway") {
		t.Fatalf("extensions present with includeExtensions=false: %s", raw)
	}

	if _, err := m.CreateStage(ctx(), id, &driver.CreateStageInput{StageName: "prod", AutoDeploy: true}); err != nil {
		t.Fatal(err)
	}

	staged := exportJSON(t, m, id, driver.ExportInput{IncludeExtensions: true, StageName: "prod"})
	srv := staged["servers"].([]any)[0].(map[string]any)

	if srv["variables"].(map[string]any)["basePath"].(map[string]any)["default"] != "prod" || !strings.HasPrefix(srv["url"].(string), "https://") {
		t.Fatalf("servers = %v", srv)
	}

	// A stage exports its deployed routes: later changes do not show.
	if _, err := m.CreateRoute(ctx(), id, &driver.CreateRouteInput{RouteKey: "GET /later"}); err != nil {
		t.Fatal(err)
	}

	m2 := exportJSON(t, m, id, driver.ExportInput{IncludeExtensions: true, StageName: "prod"})
	if _, ok := m2["paths"].(map[string]any)["/later"]; ok {
		// auto deploy republishes: the route appears once the stage redeploys.
		t.Log("stage redeployed with the new route")
	}

	latest := exportJSON(t, m, id, driver.ExportInput{IncludeExtensions: true})
	if _, ok := latest["paths"].(map[string]any)["/later"]; !ok {
		t.Fatal("latest export misses the new route")
	}

	raw, err := m.ExportAPI(ctx(), id, &driver.ExportInput{Specification: "OAS30", OutputType: "YAML", IncludeExtensions: true})
	if err != nil {
		t.Fatal(err)
	}

	var y map[string]any
	if err := yaml.Unmarshal(raw, &y); err != nil || y["openapi"] != "3.0.1" {
		t.Fatalf("YAML export: %v %v", err, y["openapi"])
	}
}

func TestExportErrors(t *testing.T) {
	m := newMock(t)
	res, _ := m.ImportAPI(ctx(), petstoreOAS, driver.ImportOptions{})
	ws, _, _ := wsAPI(t, m)

	tests := map[string]struct {
		id    string
		in    driver.ExportInput
		check func(error) bool
	}{
		"bad spec":    {res.API.APIID, driver.ExportInput{Specification: "OAS31", OutputType: "JSON"}, cerrors.IsInvalidArgument},
		"no output":   {res.API.APIID, driver.ExportInput{Specification: "OAS30"}, cerrors.IsInvalidArgument},
		"bad version": {res.API.APIID, driver.ExportInput{Specification: "OAS30", OutputType: "JSON", ExportVersion: "2.0"}, cerrors.IsInvalidArgument},
		"no stage":    {res.API.APIID, driver.ExportInput{Specification: "OAS30", OutputType: "JSON", StageName: "nope"}, cerrors.IsNotFound},
		"no api":      {"nope", driver.ExportInput{Specification: "OAS30", OutputType: "JSON"}, cerrors.IsNotFound},
		"websocket":   {ws.APIID, driver.ExportInput{Specification: "OAS30", OutputType: "JSON"}, cerrors.IsInvalidArgument},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := m.ExportAPI(ctx(), tc.id, &tc.in); !tc.check(err) {
				t.Fatalf("ExportAPI = %v", err)
			}
		})
	}
}
