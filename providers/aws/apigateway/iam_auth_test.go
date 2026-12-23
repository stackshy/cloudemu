package apigateway_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/apigateway/driver"
)

func TestInvokeAuthorizationNamesTheRoutedMethod(t *testing.T) {
	f := newDP(t)
	f.method(t, driver.PutMethodInput{AuthorizationType: "AWS_IAM"}, nil)

	arn := "arn:aws:execute-api:us-east-1:000000000000:" + f.api.ID + "/prod/GET/items"

	for _, tc := range []struct {
		stage, verb, path string
		ok                bool
	}{
		{"prod", "GET", "/items", true},
		{"prod", "get", "/items", true},
		{"prod", "GET", "//items/", true},
		{"prod", "POST", "/items", false},
		{"prod", "GET", "/other", false},
		{"dev", "GET", "/items", false},
	} {
		typ, got, ok := f.m.InvokeAuthorization(&driver.ProxyRequest{
			RestAPIID: f.api.ID, StageName: tc.stage, HTTPMethod: tc.verb, Path: tc.path,
		})
		if ok != tc.ok || ok && (typ != "AWS_IAM" || got != arn) {
			t.Errorf("%s %s%s = %q %q %v, want ok %v and %q", tc.verb, tc.stage, tc.path, typ, got, ok, tc.ok, arn)
		}
	}
}

func TestAuthFailureUsesGatewayResponses(t *testing.T) {
	f := newDP(t)
	f.method(t, driver.PutMethodInput{AuthorizationType: "AWS_IAM"}, nil)

	call := func(code string) *driver.ProxyResponse {
		resp, err := f.m.InvokeRoute(ctx(), &driver.ProxyRequest{
			RestAPIID: f.api.ID, StageName: "prod", HTTPMethod: "GET", Path: "/items",
			AuthFailure: &driver.AuthFailure{Code: code, Message: "why"},
		})
		if err != nil {
			t.Fatal(err)
		}

		return resp
	}

	for code, want := range map[string][2]string{
		"MissingAuthenticationToken": {"MissingAuthenticationTokenException", `{"message":"Missing Authentication Token"}`},
		"ExpiredToken":               {"ExpiredTokenException", `{"message":"why"}`},
		"SignatureDoesNotMatch":      {"InvalidSignatureException", `{"message":"why"}`},
		"InvalidClientTokenId":       {"InvalidSignatureException", `{"message":"why"}`},
		"AccessDenied":               {"AccessDeniedException", `{"message":"why"}`},
	} {
		resp := call(code)
		if resp.StatusCode != 403 || resp.Headers["x-amzn-ErrorType"] != want[0] || resp.Body != want[1] {
			t.Errorf("%s: %d %v %s, want 403 %v", code, resp.StatusCode, resp.Headers, resp.Body, want)
		}
	}

	if f.inv.lastPayload != nil {
		t.Fatal("a refused call reached the integration")
	}

	if _, err := f.m.PutGatewayResponse(ctx(), f.api.ID, "MISSING_AUTHENTICATION_TOKEN", &driver.PutGatewayResponseInput{
		StatusCode: "401", ResponseTemplates: map[string]string{"application/json": `{"why":"sign it"}`},
	}); err != nil {
		t.Fatal(err)
	}

	f.deploy(t, nil)

	if resp := call("MissingAuthenticationToken"); resp.StatusCode != 401 || resp.Body != `{"why":"sign it"}` {
		t.Fatalf("customized response: %d %s", resp.StatusCode, resp.Body)
	}

	// The library authenticates nobody, so the method itself stays callable.
	status(t, f.get(t, nil, nil), 200)
}

// "/a/{x}" and "/{x}/b" both match /a/b with the same score.
func TestEqualMatchesRouteToOneMethod(t *testing.T) {
	f := newDP(t)

	add := func(parent, part string) string {
		res, err := f.m.CreateResource(ctx(), f.api.ID, parent, part)
		if err != nil {
			t.Fatal(err)
		}

		return res.ID
	}

	for res, authType := range map[string]string{
		add(add(f.api.RootResourceID, "a"), "{x}"): "AWS_IAM",
		add(add(f.api.RootResourceID, "{x}"), "b"): "NONE",
	} {
		if _, err := f.m.PutMethod(ctx(), f.api.ID, res, "GET", driver.PutMethodInput{AuthorizationType: authType}); err != nil {
			t.Fatal(err)
		}

		if _, err := f.m.PutIntegration(ctx(), f.api.ID, res, "GET", driver.PutIntegrationInput{
			Type: driver.IntegrationAWSProxy, IntegrationHTTPMethod: "POST", URI: lambdaURI,
		}); err != nil {
			t.Fatal(err)
		}
	}

	f.deploy(t, nil)

	for range 100 {
		typ, _, ok := f.m.InvokeAuthorization(&driver.ProxyRequest{
			RestAPIID: f.api.ID, StageName: "prod", HTTPMethod: "GET", Path: "/a/b",
		})
		if !ok || typ != "AWS_IAM" {
			t.Fatalf("routed to a %q method, want the one below /a every time", typ)
		}
	}
}
