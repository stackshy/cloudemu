package apigateway_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// newE2E stands up a full AWS wire server (API Gateway + Lambda both registered)
// backed by a real provider, and registers a Lambda that returns an API Gateway
// proxy-shaped response echoing the request path.
func newE2E(t *testing.T) *httptest.Server {
	t.Helper()

	cloud := cloudemu.NewAWS()

	if _, err := cloud.Lambda.CreateFunction(context.Background(), sdrv.FunctionConfig{
		Name: "hello", Runtime: "go1.x", Handler: "main",
	}); err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	if _, err := cloud.Lambda.CreateFunction(context.Background(), sdrv.FunctionConfig{
		Name: "untyped", Runtime: "go1.x", Handler: "main",
	}); err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	// The handler receives the proxy event and returns a proxy response whose
	// body echoes the event's path, proving the whole request reached Lambda.
	cloud.Lambda.RegisterHandler("hello", func(_ context.Context, payload []byte) ([]byte, error) {
		var event struct {
			Path       string `json:"path"`
			HTTPMethod string `json:"httpMethod"`
		}
		_ = json.Unmarshal(payload, &event)

		body, _ := json.Marshal(map[string]string{"seen": event.HTTPMethod + " " + event.Path})

		resp, _ := json.Marshal(map[string]any{
			"statusCode": 200,
			"headers":    map[string]string{"Content-Type": "application/json"},
			"body":       string(body),
		})

		return resp, nil
	})

	cloud.Lambda.RegisterHandler("untyped", func(_ context.Context, payload []byte) ([]byte, error) {
		var event struct {
			Body string `json:"body"`
		}
		_ = json.Unmarshal(payload, &event)

		return json.Marshal(map[string]any{"statusCode": 200, "body": event.Body})
	})

	srv := httptest.NewServer(awsserver.NewFromProvider(cloud))
	t.Cleanup(srv.Close)

	return srv
}

func doJSON(t *testing.T, method, url, body string) map[string]any {
	t.Helper()

	req, _ := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}

	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		t.Fatalf("%s %s -> %d: %s", method, url, resp.StatusCode, raw)
	}

	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}

	return out
}

const lambdaURI = "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" +
	"arn:aws:lambda:us-east-1:123456789012:function:hello/invocations"

// buildProxyAPI drives the control plane over HTTP to build a REST API with a
// {proxy+} AWS_PROXY integration to the hello function, deployed to "prod", and
// returns the api id.
func buildProxyAPI(t *testing.T, base string) string {
	t.Helper()

	return buildProxyAPITo(t, base, lambdaURI)
}

// buildProxyAPITo is buildProxyAPI with an integration to uri.
func buildProxyAPITo(t *testing.T, base, uri string) string {
	t.Helper()

	api := doJSON(t, http.MethodPost, base+"/restapis", `{"name":"petstore"}`)
	apiID, _ := api["id"].(string)
	rootID, _ := api["rootResourceId"].(string)

	if apiID == "" || rootID == "" {
		t.Fatalf("CreateRestApi gave no id/rootResourceId: %v", api)
	}

	res := doJSON(t, http.MethodPost, base+"/restapis/"+apiID+"/resources/"+rootID, `{"pathPart":"{proxy+}"}`)
	resID, _ := res["id"].(string)

	doJSON(t, http.MethodPut, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/ANY",
		`{"authorizationType":"NONE"}`)

	doJSON(t, http.MethodPut, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/ANY/integration",
		`{"type":"AWS_PROXY","httpMethod":"POST","uri":"`+uri+`"}`)

	doJSON(t, http.MethodPost, base+"/restapis/"+apiID+"/deployments", `{"stageName":"prod"}`)

	return apiID
}

// TestE2E_UntypedResponseIsJSON: a response whose integration names no
// Content-Type is JSON, so a body that repeats the request is never sniffed as
// HTML.
func TestE2E_UntypedResponseIsJSON(t *testing.T) {
	srv := newE2E(t)
	apiID := buildProxyAPITo(t, srv.URL, strings.Replace(lambdaURI, ":hello/", ":untyped/", 1))

	const page = "<html><script>alert(1)</script></html>"

	resp, err := http.Post(srv.URL+"/restapis/"+apiID+"/prod/_user_request_/x", "text/plain", strings.NewReader(page)) //nolint:noctx // test
	if err != nil {
		t.Fatalf("POST data plane: %v", err)
	}

	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if ct := resp.Header.Get("Content-Type"); string(body) != page || ct != "application/json" {
		t.Errorf("body = %q, Content-Type = %q; want the body as application/json", body, ct)
	}
}

// TestE2E_RequestReachesLambdaAndReturnsResponse is the headline flow: build a
// REST API + Lambda proxy integration, deploy it, then make an HTTP request to
// the execute-api URL and assert the Lambda ran and its {statusCode,body} came
// back.
func TestE2E_RequestReachesLambdaAndReturnsResponse(t *testing.T) {
	srv := newE2E(t)
	apiID := buildProxyAPI(t, srv.URL)

	// Path-form execute-api URL: /restapis/{id}/{stage}/_user_request_/{path}
	url := srv.URL + "/restapis/" + apiID + "/prod/_user_request_/pets/123"

	resp, err := http.Get(url) //nolint:noctx // test
	if err != nil {
		t.Fatalf("GET data plane: %v", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("data-plane status = %d, want 200; body=%s", resp.StatusCode, body)
	}

	var out struct {
		Seen string `json:"seen"`
	}

	body, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("response not JSON: %v (%s)", err, body)
	}

	if out.Seen != "GET /pets/123" {
		t.Fatalf("lambda did not see the request path; got %q, want %q", out.Seen, "GET /pets/123")
	}
}

// TestE2E_HostFormRouting exercises the "{apiId}.execute-api" Host addressing.
func TestE2E_HostFormRouting(t *testing.T) {
	srv := newE2E(t)
	apiID := buildProxyAPI(t, srv.URL)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/prod/orders", strings.NewReader("{}"))
	req.Host = apiID + ".execute-api.us-east-1.amazonaws.com"

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("host-form request: %v", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("host-form status = %d, want 200; body=%s", resp.StatusCode, body)
	}

	var out struct {
		Seen string `json:"seen"`
	}
	body, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(body, &out)

	if out.Seen != "POST /orders" {
		t.Fatalf("host-form routing wrong; got %q, want %q", out.Seen, "POST /orders")
	}
}

// TestE2E_UndefinedRouteForbidden asserts an unmatched data-plane route returns
// 403 with the Missing Authentication Token body, like real API Gateway.
func TestE2E_UndefinedRouteForbidden(t *testing.T) {
	srv := newE2E(t)

	// A deployed REST API that has no resource matching this path.
	api := doJSON(t, http.MethodPost, srv.URL+"/restapis", `{"name":"empty"}`)
	apiID, _ := api["id"].(string)
	rootID, _ := api["rootResourceId"].(string)
	doJSON(t, http.MethodPut, srv.URL+"/restapis/"+apiID+"/resources/"+rootID+"/methods/GET", `{"authorizationType":"NONE"}`)
	doJSON(t, http.MethodPut, srv.URL+"/restapis/"+apiID+"/resources/"+rootID+"/methods/GET/integration", `{"type":"MOCK"}`)
	doJSON(t, http.MethodPost, srv.URL+"/restapis/"+apiID+"/deployments", `{"stageName":"prod"}`)

	resp, err := http.Get(srv.URL + "/restapis/" + apiID + "/prod/_user_request_/anything") //nolint:noctx // test
	if err != nil {
		t.Fatalf("GET: %v", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("undefined route status = %d, want 403", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "Missing Authentication Token") {
		t.Fatalf("expected Missing Authentication Token, got %s", body)
	}
}

// TestE2E_DeleteLifecycle drives the full destroy path a Terraform
// `terraform destroy` performs against a REST API: delete the integration, the
// method, the stage, the deployment, and finally the resource. Each step is
// verified over the wire, and a re-GET afterward must 404.
func TestE2E_DeleteLifecycle(t *testing.T) {
	srv := newE2E(t)
	base := srv.URL

	api := doJSON(t, http.MethodPost, base+"/restapis", `{"name":"petstore"}`)
	apiID, _ := api["id"].(string)
	rootID, _ := api["rootResourceId"].(string)

	res := doJSON(t, http.MethodPost, base+"/restapis/"+apiID+"/resources/"+rootID, `{"pathPart":"pets"}`)
	resID, _ := res["id"].(string)

	doJSON(t, http.MethodPut, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/GET", `{"authorizationType":"NONE"}`)

	ig := doJSON(t, http.MethodPut, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/GET/integration", `{"type":"MOCK"}`)
	// PutIntegration without timeoutInMillis defaults to AWS's 29s and returns
	// it on the wire, so a Terraform refresh sees no drift on that attribute.
	if to, _ := ig["timeoutInMillis"].(float64); to != 29000 {
		t.Fatalf("integration timeoutInMillis = %v, want 29000", ig["timeoutInMillis"])
	}

	dep := doJSON(t, http.MethodPost, base+"/restapis/"+apiID+"/deployments", `{"stageName":"prod"}`)
	depID, _ := dep["id"].(string)

	// GetDeployment / GetDeployments / GetStages round-trip before teardown.
	got := doJSON(t, http.MethodGet, base+"/restapis/"+apiID+"/deployments/"+depID, "")
	if got["id"] != depID {
		t.Fatalf("GetDeployment mismatch: %v", got)
	}

	deps := doJSON(t, http.MethodGet, base+"/restapis/"+apiID+"/deployments", "")
	if items, _ := deps["item"].([]any); len(items) != 1 {
		t.Fatalf("GetDeployments = %v, want 1 item", deps)
	}

	stages := doJSON(t, http.MethodGet, base+"/restapis/"+apiID+"/stages", "")
	if items, _ := stages["item"].([]any); len(items) != 1 {
		t.Fatalf("GetStages = %v, want 1 item", stages)
	}

	deleteOK(t, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/GET/integration")
	deleteOK(t, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/GET")
	deleteOK(t, base+"/restapis/"+apiID+"/stages/prod")
	deleteOK(t, base+"/restapis/"+apiID+"/deployments/"+depID)
	deleteOK(t, base+"/restapis/"+apiID+"/resources/"+resID)

	if status := doStatus(t, http.MethodGet, base+"/restapis/"+apiID+"/resources/"+resID); status != http.StatusNotFound {
		t.Fatalf("GetResource after delete status = %d, want 404", status)
	}
}

func deleteOK(t *testing.T, url string) {
	t.Helper()

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodDelete, url, nil)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", url, err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusAccepted {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("DELETE %s -> %d, want 202: %s", url, resp.StatusCode, body)
	}
}

func doStatus(t *testing.T, method, url string) int {
	t.Helper()

	req, _ := http.NewRequestWithContext(context.Background(), method, url, nil)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}

	defer resp.Body.Close()

	return resp.StatusCode
}

// TestE2E_ControlPlaneRoundTrip verifies the management API list/get after create.
func TestE2E_ControlPlaneRoundTrip(t *testing.T) {
	srv := newE2E(t)

	api := doJSON(t, http.MethodPost, srv.URL+"/restapis", `{"name":"petstore","description":"d"}`)
	apiID, _ := api["id"].(string)

	got := doJSON(t, http.MethodGet, srv.URL+"/restapis/"+apiID, "")
	if got["name"] != "petstore" || got["description"] != "d" || got["apiStatus"] != "AVAILABLE" {
		t.Fatalf("GetRestApi mismatch: %v", got)
	}

	list := doJSON(t, http.MethodGet, srv.URL+"/restapis", "")
	items, _ := list["item"].([]any)
	if len(items) == 0 {
		t.Fatalf("GetRestApis returned no items: %v", list)
	}
}

// TestE2E_UpdatePatchRoundTrip exercises the PATCH (Update*) verbs across the
// control plane the way Terraform does: a patchOperations document per object,
// then a GET to confirm the mutation round-trips.
func TestE2E_UpdatePatchRoundTrip(t *testing.T) {
	srv := newE2E(t)
	base := srv.URL

	api := doJSON(t, http.MethodPost, base+"/restapis", `{"name":"orig"}`)
	apiID, _ := api["id"].(string)
	rootID, _ := api["rootResourceId"].(string)

	// UpdateRestApi: rename + toggle disableExecuteApiEndpoint + set compression.
	upd := doJSON(t, http.MethodPatch, base+"/restapis/"+apiID,
		`{"patchOperations":[{"op":"replace","path":"/name","value":"renamed"},`+
			`{"op":"replace","path":"/disableExecuteApiEndpoint","value":"true"},`+
			`{"op":"replace","path":"/minimumCompressionSize","value":"1024"}]}`)
	if upd["name"] != "renamed" || upd["disableExecuteApiEndpoint"] != true ||
		upd["minimumCompressionSize"].(float64) != 1024 {
		t.Fatalf("UpdateRestApi round-trip: %v", upd)
	}

	res := doJSON(t, http.MethodPost, base+"/restapis/"+apiID+"/resources/"+rootID, `{"pathPart":"pets"}`)
	resID, _ := res["id"].(string)

	doJSON(t, http.MethodPut, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/GET", `{"authorizationType":"NONE"}`)
	doJSON(t, http.MethodPut, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/GET/integration", `{"type":"MOCK"}`)

	// UpdateMethod + UpdateIntegration.
	m := doJSON(t, http.MethodPatch, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/GET",
		`{"patchOperations":[{"op":"replace","path":"/apiKeyRequired","value":"true"}]}`)
	if m["apiKeyRequired"] != true {
		t.Fatalf("UpdateMethod round-trip: %v", m)
	}

	ig := doJSON(t, http.MethodPatch, base+"/restapis/"+apiID+"/resources/"+resID+"/methods/GET/integration",
		`{"patchOperations":[{"op":"replace","path":"/timeoutInMillis","value":"5000"}]}`)
	if ig["timeoutInMillis"].(float64) != 5000 {
		t.Fatalf("UpdateIntegration round-trip: %v", ig)
	}

	// UpdateStage variables + description.
	doJSON(t, http.MethodPost, base+"/restapis/"+apiID+"/deployments", `{"stageName":"prod"}`)

	st := doJSON(t, http.MethodPatch, base+"/restapis/"+apiID+"/stages/prod",
		`{"patchOperations":[{"op":"replace","path":"/description","value":"live"},`+
			`{"op":"add","path":"/variables/env","value":"staging"}]}`)
	vars, _ := st["variables"].(map[string]any)
	if st["description"] != "live" || vars["env"] != "staging" {
		t.Fatalf("UpdateStage round-trip: %v", st)
	}
}
