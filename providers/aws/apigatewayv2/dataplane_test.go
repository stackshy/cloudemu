package apigatewayv2_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/providers/aws/apigatewayv2"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const lambdaARN = "arn:aws:lambda:us-east-1:000000000000:function:fn"

// fakeLambda records the invocations and answers with a canned output.
type fakeLambda struct {
	mu      sync.Mutex
	calls   int
	last    []byte
	target  string
	out     []byte
	fnError string
	err     error
}

func (f *fakeLambda) InvokeSync(_ context.Context, arn string, payload []byte) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls++
	f.last, f.target = payload, arn

	return f.out, f.fnError, f.err
}

func (f *fakeLambda) event(t *testing.T) map[string]any {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	var ev map[string]any
	if err := json.Unmarshal(f.last, &ev); err != nil {
		t.Fatalf("event is not JSON: %v", err)
	}

	return ev
}

func (f *fakeLambda) setOut(s string) {
	f.mu.Lock()
	f.out = []byte(s)
	f.mu.Unlock()
}

// dpEnv is an HTTP API with one Lambda proxy integration and auto-deployed stage.
type dpEnv struct {
	t      *testing.T
	m      *apigatewayv2.Mock
	api    *driver.API
	integ  *driver.Integration
	lambda *fakeLambda
}

func newDP(t *testing.T, format string, routeKeys ...string) *dpEnv {
	t.Helper()

	m := newMock(t)
	fl := &fakeLambda{out: []byte(`{"statusCode":200,"body":"ok"}`)}
	m.SetLambdaInvoker(fl)

	api, err := m.CreateAPI(ctx(), &driver.CreateAPIInput{Name: "dp", ProtocolType: driver.ProtocolHTTP})
	if err != nil {
		t.Fatalf("CreateAPI: %v", err)
	}

	ig, err := m.CreateIntegration(ctx(), api.APIID, &driver.CreateIntegrationInput{
		IntegrationType: driver.IntegrationAWSProxy, IntegrationURI: lambdaARN,
		IntegrationMethod: "POST", PayloadFormatVersion: format,
	})
	if err != nil {
		t.Fatalf("CreateIntegration: %v", err)
	}

	e := &dpEnv{t: t, m: m, api: api, integ: ig, lambda: fl}

	for _, k := range routeKeys {
		e.route(k, "", "")
	}

	return e
}

func (e *dpEnv) route(key, authType, authorizerID string, scopes ...string) *driver.Route {
	e.t.Helper()

	rt, err := e.m.CreateRoute(ctx(), e.api.APIID, &driver.CreateRouteInput{
		RouteKey: key, Target: "integrations/" + e.integ.IntegrationID,
		AuthorizationType: authType, AuthorizerID: authorizerID, AuthorizationScopes: scopes,
	})
	if err != nil {
		e.t.Fatalf("CreateRoute %s: %v", key, err)
	}

	return rt
}

func (e *dpEnv) stage(name string, vars map[string]string) {
	e.t.Helper()

	if _, err := e.m.CreateStage(ctx(), e.api.APIID, &driver.CreateStageInput{
		StageName: name, AutoDeploy: true, StageVariables: vars,
	}); err != nil {
		e.t.Fatalf("CreateStage %s: %v", name, err)
	}
}

func (e *dpEnv) do(method, path string, hdr map[string]string) *driver.InvokeOutput {
	e.t.Helper()

	return e.doQ(method, path, "", hdr, nil)
}

func (e *dpEnv) doQ(method, path, query string, hdr map[string]string, body []byte) *driver.InvokeOutput {
	e.t.Helper()

	h := map[string][]string{}
	for k, v := range hdr {
		h[k] = []string{v}
	}

	out, err := e.m.InvokeAPI(ctx(), &driver.InvokeInput{
		APIID: e.api.APIID, Method: method, Path: path, RawQuery: query, Headers: h, Body: body,
		SourceIP: "192.0.2.1", Host: e.api.APIID + ".execute-api.us-east-1.amazonaws.com",
		Protocol: "HTTP/1.1", UserAgent: "test-agent",
	})
	if err != nil {
		e.t.Fatalf("InvokeAPI: %v", err)
	}

	return out
}

func wantStatus(t *testing.T, out *driver.InvokeOutput, status int, body string) {
	t.Helper()

	if out.StatusCode != status || (body != "" && string(out.Body) != body) {
		t.Fatalf("got %d %q, want %d %q", out.StatusCode, out.Body, status, body)
	}
}

func hdr(out *driver.InvokeOutput, name string) string {
	for k, v := range out.Headers {
		if strings.EqualFold(k, name) && len(v) > 0 {
			return strings.Join(v, ",")
		}
	}

	return ""
}

func TestRouteSelectionPriority(t *testing.T) {
	// The example routes of "Create routes for HTTP APIs" (HTTP API developer guide).
	e := newDP(t, "2.0", "GET /pets/dog/1", "GET /pets/dog/{id}", "GET /pets/{proxy+}", "ANY /{proxy+}", "$default")
	e.stage("$default", nil)

	tests := []struct {
		method, path, routeKey string
	}{
		{"GET", "/pets/dog/1", "GET /pets/dog/1"},
		{"GET", "/pets/dog/2", "GET /pets/dog/{id}"},
		{"GET", "/pets/cat/1", "GET /pets/{proxy+}"},
		{"POST", "/test/5", "ANY /{proxy+}"},
		{"POST", "/pets/dog/1", "ANY /{proxy+}"},
		{"GET", "/", "$default"},
	}

	for _, tc := range tests {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			e.do(tc.method, tc.path, nil)

			if got := e.lambda.event(t)["routeKey"]; got != tc.routeKey {
				t.Fatalf("%s %s routed to %v, want %s", tc.method, tc.path, got, tc.routeKey)
			}
		})
	}
}

func TestExplicitMethodBeatsANYAndPathParams(t *testing.T) {
	e := newDP(t, "2.0", "ANY /items/{id}", "GET /items/{id}", "GET /files/{proxy+}")
	e.stage("$default", nil)

	e.do("GET", "/items/42", nil)

	ev := e.lambda.event(t)
	if ev["routeKey"] != "GET /items/{id}" {
		t.Fatalf("routeKey = %v, want the explicit GET route", ev["routeKey"])
	}

	if pp := ev["pathParameters"].(map[string]any); pp["id"] != "42" {
		t.Fatalf("pathParameters = %v", pp)
	}

	e.do("GET", "/files/a/b%20c/d.txt", nil)

	if pp := e.lambda.event(t)["pathParameters"].(map[string]any); pp["proxy"] != "a/b c/d.txt" {
		t.Fatalf("greedy pathParameters = %v", pp)
	}

	e.do("DELETE", "/items/42", nil)

	if got := e.lambda.event(t)["routeKey"]; got != "ANY /items/{id}" {
		t.Fatalf("DELETE routed to %v, want ANY route", got)
	}
}

func TestNoRouteMatchIsNotFound(t *testing.T) {
	e := newDP(t, "2.0", "GET /only")
	e.stage("$default", nil)

	out := e.do("GET", "/other", nil)
	wantStatus(t, out, http.StatusNotFound, `{"message":"Not Found"}`)

	out = e.do("POST", "/only", nil)
	wantStatus(t, out, http.StatusNotFound, `{"message":"Not Found"}`)

	if e.lambda.calls != 0 {
		t.Fatalf("lambda invoked %d times for unrouted requests", e.lambda.calls)
	}
}

func TestGreedyDoesNotMatchParentPath(t *testing.T) {
	e := newDP(t, "2.0", "GET /pets/{proxy+}")
	e.stage("$default", nil)

	wantStatus(t, e.do("GET", "/pets", nil), http.StatusNotFound, "")
	wantStatus(t, e.do("GET", "/pets/", nil), http.StatusNotFound, "")
	wantStatus(t, e.do("GET", "/pets/x", nil), http.StatusOK, "ok")
}

func TestStageSelection(t *testing.T) {
	e := newDP(t, "2.0", "GET /hello")
	e.stage("prod", map[string]string{"color": "blue"})

	// Only a named stage exists: the unprefixed path has no stage to serve it.
	wantStatus(t, e.do("GET", "/hello", nil), http.StatusNotFound, `{"message":"Not Found"}`)
	wantStatus(t, e.do("GET", "/prod/hello", nil), http.StatusOK, "ok")

	ev := e.lambda.event(t)
	if ev["rawPath"] != "/prod/hello" {
		t.Fatalf("rawPath = %v, want the stage-prefixed path", ev["rawPath"])
	}

	rc := ev["requestContext"].(map[string]any)
	if rc["stage"] != "prod" || ev["stageVariables"].(map[string]any)["color"] != "blue" {
		t.Fatalf("stage context = %v / %v", rc["stage"], ev["stageVariables"])
	}

	e.stage("$default", nil)

	wantStatus(t, e.do("GET", "/hello", nil), http.StatusOK, "ok")

	if got := e.lambda.event(t)["requestContext"].(map[string]any)["stage"]; got != "$default" {
		t.Fatalf("stage = %v, want $default", got)
	}

	wantStatus(t, e.do("GET", "/prod/hello", nil), http.StatusOK, "ok")

	if got := e.lambda.event(t)["requestContext"].(map[string]any)["stage"]; got != "prod" {
		t.Fatalf("explicit stage lost to $default: %v", got)
	}
}

func TestStageWithoutDeploymentIsNotFound(t *testing.T) {
	e := newDP(t, "2.0", "GET /hello")

	if _, err := e.m.CreateStage(ctx(), e.api.APIID, &driver.CreateStageInput{StageName: "$default"}); err != nil {
		t.Fatal(err)
	}

	wantStatus(t, e.do("GET", "/hello", nil), http.StatusNotFound, `{"message":"Not Found"}`)
}

func TestManualDeploymentFreezesRoutes(t *testing.T) {
	e := newDP(t, "2.0", "GET /a")

	if _, err := e.m.CreateStage(ctx(), e.api.APIID, &driver.CreateStageInput{StageName: "$default"}); err != nil {
		t.Fatal(err)
	}

	if _, err := e.m.CreateDeployment(ctx(), e.api.APIID, &driver.CreateDeploymentInput{StageName: "$default"}); err != nil {
		t.Fatal(err)
	}

	e.route("GET /b", "", "")

	wantStatus(t, e.do("GET", "/a", nil), http.StatusOK, "ok")
	wantStatus(t, e.do("GET", "/b", nil), http.StatusNotFound, "")

	if _, err := e.m.CreateDeployment(ctx(), e.api.APIID, &driver.CreateDeploymentInput{StageName: "$default"}); err != nil {
		t.Fatal(err)
	}

	wantStatus(t, e.do("GET", "/b", nil), http.StatusOK, "ok")
}

func TestDisabledEndpointAndUnknownAPI(t *testing.T) {
	e := newDP(t, "2.0", "GET /a")
	e.stage("$default", nil)

	off := true
	if _, err := e.m.UpdateAPI(ctx(), e.api.APIID, &driver.UpdateAPIInput{DisableExecuteAPIEndpoint: &off}); err != nil {
		t.Fatal(err)
	}

	wantStatus(t, e.do("GET", "/a", nil), http.StatusForbidden, `{"message":"Forbidden"}`)

	out, _ := e.m.InvokeAPI(ctx(), &driver.InvokeInput{APIID: "nosuchapi00", Method: "GET", Path: "/"})
	wantStatus(t, out, http.StatusNotFound, `{"message":"Not Found"}`)
}

func TestPayloadV2Event(t *testing.T) {
	e := newDP(t, "2.0", "GET /items/{id}")
	e.stage("$default", map[string]string{"v": "1"})

	e.doQ("GET", "/items/7", "a=1&a=2&b=x%20y", map[string]string{
		"X-Custom": "A", "Cookie": "c1=v1; c2=v2", "Host": "h.example",
	}, []byte("hello"))

	ev := e.lambda.event(t)
	rc := ev["requestContext"].(map[string]any)
	httpCtx := rc["http"].(map[string]any)

	checks := map[string]any{
		"version": "2.0", "routeKey": "GET /items/{id}", "rawPath": "/items/7",
		"rawQueryString": "a=1&a=2&b=x%20y", "body": "hello", "isBase64Encoded": false,
	}
	for k, want := range checks {
		if ev[k] != want {
			t.Errorf("event[%s] = %v, want %v", k, ev[k], want)
		}
	}

	qs := ev["queryStringParameters"].(map[string]any)
	if qs["a"] != "1,2" || qs["b"] != "x y" {
		t.Errorf("queryStringParameters = %v", qs)
	}

	if hs := ev["headers"].(map[string]any); hs["x-custom"] != "A" || hs["host"] != "h.example" || hs["cookie"] != nil {
		t.Errorf("headers = %v, want lowercased names and no cookie header", hs)
	}

	if c := ev["cookies"].([]any); len(c) != 2 || c[0] != "c1=v1" || c[1] != "c2=v2" {
		t.Errorf("cookies = %v", c)
	}

	if httpCtx["method"] != "GET" || httpCtx["sourceIp"] != "192.0.2.1" || httpCtx["userAgent"] != "test-agent" ||
		httpCtx["protocol"] != "HTTP/1.1" || httpCtx["path"] != "/items/7" {
		t.Errorf("requestContext.http = %v", httpCtx)
	}

	if rc["apiId"] != e.api.APIID || rc["accountId"] != "000000000000" || rc["stage"] != "$default" ||
		rc["domainPrefix"] != e.api.APIID || rc["routeKey"] != "GET /items/{id}" {
		t.Errorf("requestContext = %v", rc)
	}

	if rc["timeEpoch"].(float64) != 1700000000000 {
		t.Errorf("timeEpoch = %v", rc["timeEpoch"])
	}

	if ev["stageVariables"].(map[string]any)["v"] != "1" {
		t.Errorf("stageVariables = %v", ev["stageVariables"])
	}

	if e.lambda.target != lambdaARN {
		t.Errorf("invoked %q, want %q", e.lambda.target, lambdaARN)
	}
}

func TestPayloadV1Event(t *testing.T) {
	e := newDP(t, "1.0", "GET /items/{id}")
	e.stage("$default", nil)

	e.doQ("GET", "/items/7", "a=1&a=2", map[string]string{"X-Custom": "A", "Host": "h.example"}, nil)

	ev := e.lambda.event(t)
	rc := ev["requestContext"].(map[string]any)

	if ev["version"] != "1.0" || ev["resource"] != "/items/{id}" || ev["path"] != "/items/7" || ev["httpMethod"] != "GET" {
		t.Errorf("event head = %v %v %v %v", ev["version"], ev["resource"], ev["path"], ev["httpMethod"])
	}

	if mv := ev["multiValueQueryStringParameters"].(map[string]any)["a"].([]any); len(mv) != 2 {
		t.Errorf("multiValueQueryStringParameters = %v", mv)
	}

	if ev["headers"].(map[string]any)["X-Custom"] != "A" || ev["multiValueHeaders"].(map[string]any)["X-Custom"] == nil ||
		ev["headers"].(map[string]any)["Host"] != "h.example" || ev["multiValueHeaders"].(map[string]any)["Host"] == nil {
		t.Errorf("headers = %v / %v", ev["headers"], ev["multiValueHeaders"])
	}

	if rc["routeKey"] != "GET /items/{id}" || rc["stage"] != "$default" || rc["resourcePath"] != "/items/{id}" ||
		rc["identity"].(map[string]any)["sourceIp"] != "192.0.2.1" {
		t.Errorf("requestContext = %v", rc)
	}

	if _, ok := ev["rawPath"]; ok {
		t.Errorf("a 1.0 event must not carry rawPath")
	}
}

func TestLambdaResponseMapping(t *testing.T) {
	tests := []struct {
		name, format, out string
		status            int
		body, ctype       string
		cookies           []string
	}{
		{"v2 explicit", "2.0", `{"statusCode":201,"headers":{"x-a":"b"},"body":"made"}`, 201, "made", "application/json", nil},
		{"v2 explicit text type", "2.0", `{"statusCode":200,"headers":{"Content-Type":"text/plain"},"body":"hi"}`, 200, "hi", "text/plain", nil},
		{"v2 cookies", "2.0", `{"statusCode":200,"cookies":["a=1","b=2"],"body":"x"}`, 200, "x", "application/json", []string{"a=1", "b=2"}},
		{"v2 string inferred", "2.0", `"Hello from Lambda!"`, 200, "Hello from Lambda!", "application/json", nil},
		{"v2 object inferred", "2.0", `{"message":"Hello from Lambda!"}`, 200, `{"message":"Hello from Lambda!"}`, "application/json", nil},
		{"v2 base64", "2.0", `{"statusCode":200,"isBase64Encoded":true,"body":"` + base64.StdEncoding.EncodeToString([]byte("bin")) + `"}`, 200, "bin", "application/json", nil},
		{"v2 not json", "2.0", `not json`, 500, `{"message":"Internal Server Error"}`, "application/json", nil},
		{"v2 bad status", "2.0", `{"statusCode":99}`, 500, `{"message":"Internal Server Error"}`, "application/json", nil},
		{"v1 explicit", "1.0", `{"statusCode":202,"body":"b","multiValueHeaders":{"X-M":["1","2"]}}`, 202, "b", "", nil},
		{"v1 no statusCode is malformed", "1.0", `{"message":"x"}`, 500, `{"message":"Internal Server Error"}`, "application/json", nil},
		{"v1 string is malformed", "1.0", `"hello"`, 500, `{"message":"Internal Server Error"}`, "application/json", nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newDP(t, tc.format, "GET /x")
			e.stage("$default", nil)
			e.lambda.setOut(tc.out)

			out := e.do("GET", "/x", nil)
			wantStatus(t, out, tc.status, tc.body)

			if tc.ctype != "" && hdr(out, "content-type") != tc.ctype {
				t.Errorf("content-type = %q, want %q", hdr(out, "content-type"), tc.ctype)
			}

			if len(tc.cookies) > 0 && strings.Join(out.Headers["Set-Cookie"], "|") != strings.Join(tc.cookies, "|") {
				t.Errorf("Set-Cookie = %v", out.Headers["Set-Cookie"])
			}
		})
	}
}

func TestLambdaFailureModes(t *testing.T) {
	e := newDP(t, "2.0", "GET /x")
	e.stage("$default", nil)

	e.lambda.fnError = "Unhandled"
	wantStatus(t, e.do("GET", "/x", nil), 500, `{"message":"Internal Server Error"}`)

	e.lambda.fnError, e.lambda.err = "", errors.New("boom")
	wantStatus(t, e.do("GET", "/x", nil), 500, `{"message":"Internal Server Error"}`)

	// A Lambda integration with no Lambda backend wired.
	m := newMock(t)
	api, _ := m.CreateAPI(ctx(), &driver.CreateAPIInput{
		Name: "q", ProtocolType: driver.ProtocolHTTP, Target: lambdaARN,
	})

	out, _ := m.InvokeAPI(ctx(), &driver.InvokeInput{APIID: api.APIID, Method: "GET", Path: "/"})
	wantStatus(t, out, 500, `{"message":"Internal Server Error"}`)
}

func TestEchoStubMarker(t *testing.T) {
	e := newDP(t, "1.0", "GET /x")
	e.stage("$default", nil)

	// A function with no handler echoes the event; v1 would call that malformed
	// but the emulator serves it, marked.
	e.lambda.setOut("")
	e.lambda.mu.Lock()
	e.lambda.out = nil
	e.lambda.mu.Unlock()

	echo := &echoLambda{}
	e.m.SetLambdaInvoker(echo)

	out := e.do("GET", "/x", nil)
	wantStatus(t, out, 200, "")

	if hdr(out, "x-cloudemu-lambda-stub") != "true" {
		t.Fatalf("stub marker missing: %v", out.Headers)
	}

	if !strings.Contains(string(out.Body), `"version":"1.0"`) {
		t.Fatalf("echo body = %s", out.Body)
	}
}

type echoLambda struct{}

func (*echoLambda) InvokeSync(_ context.Context, _ string, p []byte) ([]byte, string, error) {
	return p, "", nil
}

func TestQuickCreateLambdaTarget(t *testing.T) {
	m := newMock(t)
	fl := &fakeLambda{out: []byte(`{"statusCode":200,"body":"quick"}`)}
	m.SetLambdaInvoker(fl)

	api, err := m.CreateAPI(ctx(), &driver.CreateAPIInput{Name: "q", ProtocolType: driver.ProtocolHTTP, Target: lambdaARN})
	if err != nil {
		t.Fatal(err)
	}

	out, _ := m.InvokeAPI(ctx(), &driver.InvokeInput{APIID: api.APIID, Method: "POST", Path: "/any/thing", Body: []byte("{}")})
	wantStatus(t, out, 200, "quick")

	if ev := fl.event(t); ev["version"] != "2.0" || ev["routeKey"] != "$default" {
		t.Fatalf("quick-create event = %v / %v", ev["version"], ev["routeKey"])
	}
}

func TestStageVariableInIntegrationURI(t *testing.T) {
	m := newMock(t)
	fl := &fakeLambda{out: []byte(`"ok"`)}
	m.SetLambdaInvoker(fl)

	api, _ := m.CreateAPI(ctx(), &driver.CreateAPIInput{Name: "sv", ProtocolType: driver.ProtocolHTTP})
	ig, _ := m.CreateIntegration(ctx(), api.APIID, &driver.CreateIntegrationInput{
		IntegrationType: driver.IntegrationAWSProxy, PayloadFormatVersion: "2.0",
		IntegrationURI: "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:000000000000:function:${stageVariables.fn}/invocations",
	})
	_, _ = m.CreateRoute(ctx(), api.APIID, &driver.CreateRouteInput{RouteKey: "$default", Target: "integrations/" + ig.IntegrationID})
	_, _ = m.CreateStage(ctx(), api.APIID, &driver.CreateStageInput{
		StageName: "$default", AutoDeploy: true, StageVariables: map[string]string{"fn": "dyn"},
	})

	out, _ := m.InvokeAPI(ctx(), &driver.InvokeInput{APIID: api.APIID, Method: "GET", Path: "/"})
	wantStatus(t, out, 200, "ok")

	if fl.target != "arn:aws:lambda:us-east-1:000000000000:function:dyn" {
		t.Fatalf("target = %q", fl.target)
	}

	// An undefined stage variable is a configuration error.
	if _, err := m.UpdateStage(ctx(), api.APIID, "$default", &driver.UpdateStageInput{StageVariables: map[string]string{}}); err != nil {
		t.Fatal(err)
	}

	out, _ = m.InvokeAPI(ctx(), &driver.InvokeInput{APIID: api.APIID, Method: "GET", Path: "/"})
	wantStatus(t, out, 500, "")
}

func TestCORS(t *testing.T) {
	e := newDP(t, "2.0", "GET /x", "OPTIONS /x")
	e.stage("$default", nil)

	cors := &driver.Cors{
		AllowOrigins: []string{"https://app.example.com"}, AllowMethods: []string{"GET", "POST"},
		AllowHeaders: []string{"authorization"}, ExposeHeaders: []string{"x-id"}, MaxAge: 300, AllowCredentials: true,
	}
	if _, err := e.m.UpdateAPI(ctx(), e.api.APIID, &driver.UpdateAPIInput{CorsConfiguration: cors}); err != nil {
		t.Fatal(err)
	}

	pre := map[string]string{"Origin": "https://app.example.com", "Access-Control-Request-Method": "GET"}

	out := e.do("OPTIONS", "/x", pre)
	wantStatus(t, out, 204, "")

	want := map[string]string{
		"access-control-allow-origin": "https://app.example.com", "access-control-allow-methods": "GET, POST",
		"access-control-allow-headers": "authorization", "access-control-max-age": "300",
		"access-control-allow-credentials": "true",
	}
	for k, v := range want {
		if hdr(out, k) != v {
			t.Errorf("preflight %s = %q, want %q", k, hdr(out, k), v)
		}
	}

	if e.lambda.calls != 0 {
		t.Fatalf("an OPTIONS route was invoked for a preflight (%d calls)", e.lambda.calls)
	}

	// Disallowed origin: still answered by the gateway, with no CORS headers.
	out = e.do("OPTIONS", "/x", map[string]string{"Origin": "https://evil.example", "Access-Control-Request-Method": "GET"})
	wantStatus(t, out, 204, "")

	if hdr(out, "access-control-allow-origin") != "" {
		t.Errorf("disallowed origin got CORS headers: %v", out.Headers)
	}

	// An OPTIONS without Access-Control-Request-Method is not a preflight.
	e.do("OPTIONS", "/x", map[string]string{"Origin": "https://app.example.com"})

	if e.lambda.calls != 1 {
		t.Fatalf("plain OPTIONS did not reach its route (%d calls)", e.lambda.calls)
	}

	// Simple response: configured headers replace whatever the backend sent.
	e.lambda.setOut(`{"statusCode":200,"headers":{"Access-Control-Allow-Origin":"*"},"body":"b"}`)

	out = e.do("GET", "/x", map[string]string{"Origin": "https://app.example.com"})
	if hdr(out, "access-control-allow-origin") != "https://app.example.com" || hdr(out, "access-control-expose-headers") != "x-id" {
		t.Errorf("GET CORS headers = %v", out.Headers)
	}

	out = e.do("GET", "/x", map[string]string{"Origin": "https://evil.example"})
	if hdr(out, "access-control-allow-origin") != "" {
		t.Errorf("backend CORS header leaked for disallowed origin: %v", out.Headers)
	}
}

func TestCORSWildcards(t *testing.T) {
	e := newDP(t, "2.0", "GET /x")
	e.stage("$default", nil)

	_, _ = e.m.UpdateAPI(ctx(), e.api.APIID, &driver.UpdateAPIInput{CorsConfiguration: &driver.Cors{
		AllowOrigins: []string{"https://*"}, AllowMethods: []string{"*"}, AllowHeaders: []string{"*"},
	}})

	out := e.do("OPTIONS", "/x", map[string]string{
		"Origin": "https://a.b", "Access-Control-Request-Method": "PUT", "Access-Control-Request-Headers": "x-a,x-b",
	})

	if hdr(out, "access-control-allow-origin") != "https://a.b" || hdr(out, "access-control-allow-headers") != "x-a,x-b" {
		t.Fatalf("wildcard preflight = %v", out.Headers)
	}

	out = e.do("OPTIONS", "/x", map[string]string{"Origin": "http://a.b", "Access-Control-Request-Method": "PUT"})
	if hdr(out, "access-control-allow-origin") != "" {
		t.Fatalf("http origin matched https://*: %v", out.Headers)
	}
}

func TestNoCORSConfigPassesOptionsToRoute(t *testing.T) {
	e := newDP(t, "2.0", "OPTIONS /x")
	e.stage("$default", nil)

	out := e.do("OPTIONS", "/x", map[string]string{"Origin": "https://a", "Access-Control-Request-Method": "GET"})
	wantStatus(t, out, 200, "ok")

	if e.lambda.calls != 1 {
		t.Fatalf("calls = %d", e.lambda.calls)
	}
}

const (
	testIssuer = "https://idp.example.com/pool"
	testAud    = "client-1"
)

func makeJWT(claims map[string]any) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)

		return base64.RawURLEncoding.EncodeToString(b)
	}

	return enc(map[string]string{"alg": "RS256", "typ": "JWT"}) + "." + enc(claims) + ".sig"
}

func goodClaims() map[string]any {
	return map[string]any{
		"iss": testIssuer, "aud": testAud, "sub": "u1", "scope": "read write",
		"exp": float64(1700003600), "iat": float64(1699999000),
	}
}

func (e *dpEnv) jwtRoute(identity []string, scopes ...string) *driver.Authorizer {
	e.t.Helper()

	az, err := e.m.CreateAuthorizer(ctx(), e.api.APIID, &driver.CreateAuthorizerInput{
		Name: "jwt", AuthorizerType: "JWT", IdentitySource: identity,
		JWTConfiguration: &driver.JWTConfiguration{Issuer: testIssuer, Audience: []string{testAud}},
	})
	if err != nil {
		e.t.Fatalf("CreateAuthorizer: %v", err)
	}

	e.route("GET /secure", "JWT", az.AuthorizerID, scopes...)

	return az
}

func TestJWTAuthorizer(t *testing.T) {
	e := newDP(t, "2.0")
	e.jwtRoute([]string{"$request.header.Authorization"}, "write")
	e.stage("$default", nil)

	bearer := func(c map[string]any) map[string]string {
		return map[string]string{"Authorization": "Bearer " + makeJWT(c)}
	}

	with := func(k string, v any) map[string]any {
		c := goodClaims()
		c[k] = v

		return c
	}

	tests := []struct {
		name   string
		hdrs   map[string]string
		status int
	}{
		{"no token", nil, 401},
		{"garbage token", map[string]string{"Authorization": "Bearer nope"}, 401},
		{"ok with Bearer", bearer(goodClaims()), 200},
		{"ok without Bearer prefix", map[string]string{"authorization": makeJWT(goodClaims())}, 200},
		{"wrong issuer", bearer(with("iss", "https://other")), 401},
		{"wrong audience", bearer(with("aud", "other")), 401},
		{"audience list", bearer(with("aud", []any{"x", testAud})), 200},
		{"client_id used when aud absent", bearer(func() map[string]any {
			c := goodClaims()
			delete(c, "aud")
			c["client_id"] = testAud

			return c
		}()), 200},
		{"expired", bearer(with("exp", float64(1699999999))), 401},
		{"not before in future", bearer(with("nbf", float64(1700003000))), 401},
		{"issued in future", bearer(with("iat", float64(1700003000))), 401},
		{"missing exp", bearer(func() map[string]any {
			c := goodClaims()
			delete(c, "exp")

			return c
		}()), 401},
		{"scope missing", bearer(with("scope", "read")), 403},
		{"scp claim carries scope", bearer(func() map[string]any {
			c := goodClaims()
			delete(c, "scope")
			c["scp"] = []any{"write"}

			return c
		}()), 200},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := e.do("GET", "/secure", tc.hdrs)
			if out.StatusCode != tc.status {
				t.Fatalf("status = %d (%s), want %d", out.StatusCode, out.Body, tc.status)
			}

			switch tc.status {
			case 401:
				if string(out.Body) != `{"message":"Unauthorized"}` || !strings.HasPrefix(hdr(out, "www-authenticate"), "Bearer") {
					t.Fatalf("401 = %s / %v", out.Body, out.Headers)
				}
			case 403:
				if string(out.Body) != `{"message":"Forbidden"}` {
					t.Fatalf("403 body = %s", out.Body)
				}
			}
		})
	}

	e.do("GET", "/secure", bearer(goodClaims()))

	jwt := e.lambda.event(t)["requestContext"].(map[string]any)["authorizer"].(map[string]any)["jwt"].(map[string]any)
	if jwt["claims"].(map[string]any)["sub"] != "u1" || len(jwt["scopes"].([]any)) != 2 {
		t.Fatalf("authorizer.jwt = %v", jwt)
	}
}

func TestJWTQueryStringIdentitySource(t *testing.T) {
	e := newDP(t, "2.0")
	e.jwtRoute([]string{"$request.querystring.access_token"})
	e.stage("$default", nil)

	wantStatus(t, e.do("GET", "/secure", nil), 401, "")
	wantStatus(t, e.doQ("GET", "/secure", "access_token="+makeJWT(goodClaims()), nil, nil), 200, "ok")
}

func TestCustomAuthorizerNotYetServedFailsClosed(t *testing.T) {
	e := newDP(t, "2.0")

	az, err := e.m.CreateAuthorizer(ctx(), e.api.APIID, &driver.CreateAuthorizerInput{
		Name: "lam", AuthorizerType: "REQUEST", AuthorizerURI: "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + lambdaARN + "/invocations",
		AuthorizerPayloadFormatVersion: "2.0", IdentitySource: []string{"$request.header.Authorization"},
	})
	if err != nil {
		t.Fatal(err)
	}

	e.route("GET /secure", "CUSTOM", az.AuthorizerID)
	e.stage("$default", nil)

	wantStatus(t, e.do("GET", "/secure", map[string]string{"Authorization": "x"}), 500, "")

	if e.lambda.calls != 0 {
		t.Fatal("route behind an unserved authorizer reached its integration")
	}
}

func TestAuthorizerChangeAfterManualDeployment(t *testing.T) {
	e := newDP(t, "2.0")
	az := e.jwtRoute([]string{"$request.header.Authorization"})

	if _, err := e.m.CreateStage(ctx(), e.api.APIID, &driver.CreateStageInput{StageName: "$default"}); err != nil {
		t.Fatal(err)
	}

	deploy := func() {
		if _, err := e.m.CreateDeployment(ctx(), e.api.APIID, &driver.CreateDeploymentInput{StageName: "$default"}); err != nil {
			t.Fatal(err)
		}
	}

	deploy()

	issuer := "https://rotated"
	if _, err := e.m.UpdateAuthorizer(ctx(), e.api.APIID, az.AuthorizerID, &driver.UpdateAuthorizerInput{
		JWTConfiguration: &driver.JWTConfiguration{Issuer: issuer, Audience: []string{testAud}},
	}); err != nil {
		t.Fatal(err)
	}

	hdrs := map[string]string{"Authorization": makeJWT(goodClaims())}

	// The stage still serves the deployment taken before the change.
	wantStatus(t, e.do("GET", "/secure", hdrs), 200, "ok")

	deploy()
	wantStatus(t, e.do("GET", "/secure", hdrs), 401, "")

	c := goodClaims()
	c["iss"] = issuer

	wantStatus(t, e.do("GET", "/secure", map[string]string{"Authorization": makeJWT(c)}), 200, "ok")
}

func TestAuthorizerChangeAutoDeployStage(t *testing.T) {
	e := newDP(t, "2.0")
	az := e.jwtRoute([]string{"$request.header.Authorization"})
	e.stage("$default", nil)

	if _, err := e.m.UpdateAuthorizer(ctx(), e.api.APIID, az.AuthorizerID, &driver.UpdateAuthorizerInput{
		JWTConfiguration: &driver.JWTConfiguration{Issuer: "https://rotated", Audience: []string{testAud}},
	}); err != nil {
		t.Fatal(err)
	}

	wantStatus(t, e.do("GET", "/secure", map[string]string{"Authorization": makeJWT(goodClaims())}), 401, "")
}

func TestRequestSizeLimit(t *testing.T) {
	e := newDP(t, "2.0", "POST /x")
	e.stage("$default", nil)

	atLimit := []byte(strings.Repeat("a", 6<<20-4096))
	wantStatus(t, e.doQ("POST", "/x", "", nil, atLimit), 200, "ok")

	over := []byte(strings.Repeat("a", 6<<20+1))
	wantStatus(t, e.doQ("POST", "/x", "", nil, over), 413, `{"message":"Request Entity Too Large"}`)
}

func TestResponseSizeLimit(t *testing.T) {
	e := newDP(t, "2.0", "GET /x")
	e.stage("$default", nil)

	e.lambda.setOut(fmt.Sprintf(`{"statusCode":200,"body":%q}`, strings.Repeat("a", 10<<20+1)))
	wantStatus(t, e.do("GET", "/x", nil), 500, "")
}

func TestBinaryBodyIsBase64(t *testing.T) {
	e := newDP(t, "2.0", "POST /x")
	e.stage("$default", nil)

	e.doQ("POST", "/x", "", nil, []byte{0xff, 0xfe, 0x00})

	ev := e.lambda.event(t)
	if ev["isBase64Encoded"] != true || ev["body"] != base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 0x00}) {
		t.Fatalf("binary body event = %v %v", ev["isBase64Encoded"], ev["body"])
	}
}

func TestIDReservedAvoidsCollision(t *testing.T) {
	m := newMock(t)

	reserved := map[string]bool{}
	m.SetIDReserved(func(id string) bool { return reserved[id] })

	first, _ := m.CreateAPI(ctx(), &driver.CreateAPIInput{Name: "a", ProtocolType: driver.ProtocolHTTP})
	if !m.HasAPI(first.APIID) {
		t.Fatal("HasAPI false for a created API")
	}

	calls := 0
	m.SetIDReserved(func(string) bool { calls++; return calls <= 3 })

	api, err := m.CreateAPI(ctx(), &driver.CreateAPIInput{Name: "b", ProtocolType: driver.ProtocolHTTP})
	if err != nil || api.APIID == "" {
		t.Fatalf("CreateAPI: %v", err)
	}

	if calls != 4 {
		t.Fatalf("id regenerated %d times, want 3 retries then success (4 checks), got %d checks", calls-1, calls)
	}
}

func TestConcurrentInvokeWithControlPlaneChurn(t *testing.T) {
	e := newDP(t, "2.0", "GET /x")
	e.stage("$default", nil)

	var wg sync.WaitGroup

	deadline := time.Now().Add(300 * time.Millisecond)

	for i := 0; i < 4; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for time.Now().Before(deadline) {
				out := e.do("GET", "/x", nil)
				if out.StatusCode != 200 && out.StatusCode != 404 {
					t.Errorf("status %d", out.StatusCode)
					return
				}
			}
		}()
	}

	wg.Add(1)

	go func() {
		defer wg.Done()

		for i := 0; time.Now().Before(deadline); i++ {
			ts := fmt.Sprintf("%d", i)
			uri := lambdaARN + ts

			if _, err := e.m.UpdateIntegration(ctx(), e.api.APIID, e.integ.IntegrationID, &driver.UpdateIntegrationInput{IntegrationURI: &uri}); err != nil {
				t.Errorf("UpdateIntegration: %v", err)
				return
			}

			rt, err := e.m.CreateRoute(ctx(), e.api.APIID, &driver.CreateRouteInput{RouteKey: "GET /tmp" + ts})
			if err == nil {
				_ = e.m.DeleteRoute(ctx(), e.api.APIID, rt.RouteID)
			}

			_, _ = e.m.CreateDeployment(ctx(), e.api.APIID, &driver.CreateDeploymentInput{StageName: "$default"})
		}
	}()

	wg.Wait()
}
