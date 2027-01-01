package apigatewayv2_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	apidriver "github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	dpAccount   = "123456789012"
	dpFunction  = "web"
	dpFunctionA = "arn:aws:lambda:us-east-1:" + dpAccount + ":function:" + dpFunction
)

// invoke sends a data-plane request to srv addressed to the execute-api host of apiID.
func invoke(t *testing.T, srv *httptest.Server, apiID, method, path string, hdr map[string]string, body string) (int, http.Header, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Host = apiID + ".execute-api.us-east-1.amazonaws.com"

	for k, v := range hdr {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, resp.Header, string(b)
}

// newDataPlaneServer returns a server whose Lambda function runs a real Go
// handler that answers like a typical proxy function.
func newDataPlaneServer(t *testing.T, enforce bool) *httptest.Server {
	t.Helper()

	cloud := cloudemu.NewAWS()

	if _, err := cloud.Lambda.CreateFunction(context.Background(), serverlessdriver.FunctionConfig{
		Name: dpFunction, Runtime: "python3.12", Handler: "index.handler", Memory: 128, Timeout: 3,
	}); err != nil {
		t.Fatal(err)
	}

	cloud.Lambda.RegisterHandler(dpFunction, func(_ context.Context, payload []byte) ([]byte, error) {
		var ev struct {
			RouteKey       string            `json:"routeKey"`
			RawPath        string            `json:"rawPath"`
			PathParameters map[string]string `json:"pathParameters"`
			Body           string            `json:"body"`
			Headers        map[string]string `json:"headers"`
		}

		_ = json.Unmarshal(payload, &ev)

		out, _ := json.Marshal(map[string]any{
			"statusCode": 201,
			"headers":    map[string]string{"X-Route": ev.RouteKey, "Content-Type": "text/plain", "Host": ev.Headers["host"]},
			"cookies":    []string{"s=1"},
			"body":       "path=" + ev.RawPath + " id=" + ev.PathParameters["id"] + " body=" + ev.Body,
		})

		return out, nil
	})

	d := awsserver.DriversFrom(cloud)
	d.EnforceAuth = enforce

	srv := httptest.NewServer(awsserver.New(d))
	t.Cleanup(srv.Close)

	return srv
}

func createHTTPAPI(t *testing.T, base, body string) string {
	t.Helper()

	return newAPI(t, base, body)
}

func buildRoutedAPI(t *testing.T, base string) string {
	t.Helper()

	apiID := createHTTPAPI(t, base, `{"name":"web","protocolType":"HTTP"}`)
	ig := mustDo(t, http.MethodPost, base+"/v2/apis/"+apiID+"/integrations",
		`{"integrationType":"AWS_PROXY","integrationUri":"`+dpFunctionA+`","payloadFormatVersion":"2.0"}`, http.StatusCreated)
	target := "integrations/" + ig["integrationId"].(string)

	mustDo(t, http.MethodPost, base+"/v2/apis/"+apiID+"/routes", `{"routeKey":"GET /items/{id}","target":"`+target+`"}`, http.StatusCreated)
	mustDo(t, http.MethodPost, base+"/v2/apis/"+apiID+"/routes", `{"routeKey":"POST /items","target":"`+target+`"}`, http.StatusCreated)
	mustDo(t, http.MethodPost, base+"/v2/apis/"+apiID+"/stages", `{"stageName":"$default","autoDeploy":true}`, http.StatusCreated)

	return apiID
}

func TestDataPlaneInvokesRealLambdaHandler(t *testing.T) {
	srv := newDataPlaneServer(t, false)
	apiID := buildRoutedAPI(t, srv.URL)

	status, hdr, body := invoke(t, srv, apiID, http.MethodGet, "/items/9?x=1", nil, "")
	if status != http.StatusCreated || body != "path=/items/9 id=9 body=" {
		t.Fatalf("GET = %d %q", status, body)
	}

	if body2 := hdr.Get("Host"); body2 != apiID+".execute-api.us-east-1.amazonaws.com" {
		t.Fatalf("event host header = %q", body2)
	}

	if hdr.Get("X-Route") != "GET /items/{id}" || hdr.Get("Content-Type") != "text/plain" || hdr.Get("Set-Cookie") != "s=1" {
		t.Fatalf("headers = %v", hdr)
	}

	status, _, body = invoke(t, srv, apiID, http.MethodPost, "/items", nil, "payload")
	if status != http.StatusCreated || !strings.HasSuffix(body, "body=payload") {
		t.Fatalf("POST = %d %q", status, body)
	}

	status, _, body = invoke(t, srv, apiID, http.MethodGet, "/nope", nil, "")
	if status != http.StatusNotFound || body != `{"message":"Not Found"}` {
		t.Fatalf("unrouted = %d %q", status, body)
	}
}

func TestDataPlaneCORSPreflightOverTheWire(t *testing.T) {
	srv := newDataPlaneServer(t, false)
	apiID := createHTTPAPI(t, srv.URL, `{"name":"c","protocolType":"HTTP","corsConfiguration":{"allowOrigins":["https://a.example"],"allowMethods":["GET"],"maxAge":60}}`)

	status, hdr, _ := invoke(t, srv, apiID, http.MethodOptions, "/anything", map[string]string{
		"Origin": "https://a.example", "Access-Control-Request-Method": "GET",
	}, "")
	if status != http.StatusNoContent || hdr.Get("Access-Control-Allow-Origin") != "https://a.example" ||
		hdr.Get("Access-Control-Allow-Methods") != "GET" || hdr.Get("Access-Control-Max-Age") != "60" {
		t.Fatalf("preflight = %d %v", status, hdr)
	}
}

func TestDataPlaneJWTOverTheWire(t *testing.T) {
	srv := newDataPlaneServer(t, false)
	base := srv.URL
	apiID := createHTTPAPI(t, base, `{"name":"j","protocolType":"HTTP"}`)

	az := mustDo(t, http.MethodPost, base+"/v2/apis/"+apiID+"/authorizers",
		`{"name":"jwt","authorizerType":"JWT","identitySource":["$request.header.Authorization"],"jwtConfiguration":{"issuer":"https://idp","audience":["c1"]}}`, http.StatusCreated)
	ig := mustDo(t, http.MethodPost, base+"/v2/apis/"+apiID+"/integrations",
		`{"integrationType":"AWS_PROXY","integrationUri":"`+dpFunctionA+`","payloadFormatVersion":"2.0"}`, http.StatusCreated)
	mustDo(t, http.MethodPost, base+"/v2/apis/"+apiID+"/routes",
		`{"routeKey":"GET /s","target":"integrations/`+ig["integrationId"].(string)+`","authorizationType":"JWT","authorizerId":"`+az["authorizerId"].(string)+`"}`, http.StatusCreated)
	mustDo(t, http.MethodPost, base+"/v2/apis/"+apiID+"/stages", `{"stageName":"$default","autoDeploy":true}`, http.StatusCreated)

	status, hdr, body := invoke(t, srv, apiID, http.MethodGet, "/s", nil, "")
	if status != http.StatusUnauthorized || body != `{"message":"Unauthorized"}` || hdr.Get("Www-Authenticate") == "" {
		t.Fatalf("no token = %d %q %v", status, body, hdr)
	}

	token := dpJWT(`{"iss":"https://idp","aud":"c1","exp":4102444800}`)

	status, _, _ = invoke(t, srv, apiID, http.MethodGet, "/s", map[string]string{"Authorization": "Bearer " + token}, "")
	if status != http.StatusCreated {
		t.Fatalf("valid token = %d", status)
	}
}

func dpJWT(claims string) string {
	enc := func(s string) string {
		return strings.TrimRight(strings.NewReplacer("+", "-", "/", "_").Replace(b64(s)), "=")
	}

	return enc(`{"alg":"RS256"}`) + "." + enc(claims) + ".sig"
}

// TestHTTPAndRESTAPIsRouteToTheirOwnHandler runs a REST API and an HTTP API on
// one server: each execute-api host reaches its own data plane, and an unknown
// id keeps v1's answer.
func TestHTTPAndRESTAPIsRouteToTheirOwnHandler(t *testing.T) {
	srv := newDataPlaneServer(t, false)
	httpID := buildRoutedAPI(t, srv.URL)

	rest := mustDo(t, http.MethodPost, srv.URL+"/restapis", `{"name":"rest"}`, http.StatusCreated)
	restID := rest["id"].(string)
	rootID := rest["rootResourceId"].(string)

	mustDo(t, http.MethodPut, srv.URL+"/restapis/"+restID+"/resources/"+rootID+"/methods/GET", `{"authorizationType":"NONE"}`, http.StatusCreated)
	mustDo(t, http.MethodPut, srv.URL+"/restapis/"+restID+"/resources/"+rootID+"/methods/GET/integration",
		`{"type":"MOCK","requestTemplates":{"application/json":"{\"statusCode\":200}"}}`, http.StatusCreated)
	mustDo(t, http.MethodPut, srv.URL+"/restapis/"+restID+"/resources/"+rootID+"/methods/GET/responses/200", `{}`, http.StatusCreated)
	mustDo(t, http.MethodPut, srv.URL+"/restapis/"+restID+"/resources/"+rootID+"/methods/GET/integration/responses/200",
		`{"responseTemplates":{"application/json":"rest-ok"}}`, http.StatusCreated)
	mustDo(t, http.MethodPost, srv.URL+"/restapis/"+restID+"/deployments", `{"stageName":"prod"}`, http.StatusCreated)

	if restID == httpID {
		t.Fatal("REST and HTTP API ids collided")
	}

	status, _, body := invoke(t, srv, restID, http.MethodGet, "/prod/", nil, "")
	if status != http.StatusOK || body != "rest-ok" {
		t.Fatalf("REST API = %d %q", status, body)
	}

	status, _, body = invoke(t, srv, httpID, http.MethodGet, "/items/1", nil, "")
	if status != http.StatusCreated || !strings.Contains(body, "id=1") {
		t.Fatalf("HTTP API = %d %q", status, body)
	}

	// A REST API id is not an HTTP API: the v2 handler leaves it to v1, which
	// has no route for the v2-style unstaged path.
	status, _, _ = invoke(t, srv, restID, http.MethodGet, "/items/1", nil, "")
	if status == http.StatusCreated {
		t.Fatal("REST API id served by the HTTP API handler")
	}

	status, _, body = invoke(t, srv, "unknownid00", http.MethodGet, "/x/y", nil, "")
	if status != http.StatusForbidden || !strings.Contains(body, "Missing Authentication Token") {
		t.Fatalf("unknown id = %d %q, want v1's 403", status, body)
	}
}

// TestDataPlaneUnsignedUnderEnforcedAuth shows invocations need no SigV4 while
// the control plane still does.
func TestDataPlaneUnsignedUnderEnforcedAuth(t *testing.T) {
	cloud := cloudemu.NewAWS()
	if _, err := cloud.APIGatewayV2.CreateAPI(context.Background(), &apidriver.CreateAPIInput{Name: "e", ProtocolType: apidriver.ProtocolHTTP}); err != nil {
		t.Fatal(err)
	}

	d := awsserver.DriversFrom(cloud)
	d.EnforceAuth = true

	srv := httptest.NewServer(awsserver.New(d))
	defer srv.Close()

	apis, _, _ := cloud.APIGatewayV2.GetAPIs(context.Background(), nil)
	if len(apis) != 1 {
		t.Fatalf("apis = %d", len(apis))
	}

	status, _, body := invoke(t, srv, apis[0].APIID, http.MethodGet, "/", nil, "")
	if status != http.StatusNotFound || body != `{"message":"Not Found"}` {
		t.Fatalf("unsigned invoke = %d %q, want the gateway's own 404 (not an auth failure)", status, body)
	}

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/v2/apis", nil)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned control plane = %d, want an auth failure", resp.StatusCode)
	}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestDataPlaneRejectsOversizedRequestBody(t *testing.T) {
	srv := newDataPlaneServer(t, false)
	apiID := buildRoutedAPI(t, srv.URL)

	status, _, body := invoke(t, srv, apiID, http.MethodPost, "/items", nil, strings.Repeat("a", 6<<20+1))
	if status != http.StatusRequestEntityTooLarge || body != `{"message":"Request Entity Too Large"}` {
		t.Fatalf("oversized = %d %q", status, body)
	}
}
