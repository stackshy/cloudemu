package aws

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"

	cloudemu "github.com/stackshy/cloudemu/v2"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	apigwdriver "github.com/stackshy/cloudemu/v2/services/apigateway/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	sdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const iamAuthDomain = "api.example.com"

// iamAuthAPI deploys stage prod of an API with one MOCK GET resource per
// authorization type, reachable through a custom domain too, and returns its id.
func iamAuthAPI(t *testing.T, cloud *awsprovider.Provider) string {
	t.Helper()

	ctx := context.Background()
	gw := cloud.APIGateway

	check := func(err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}

	api, err := gw.CreateRestAPI(ctx, &apigwdriver.CreateRestAPIInput{Name: "a"})
	check(err)

	pool, err := gw.CreateAuthorizer(ctx, api.ID, &apigwdriver.CreateAuthorizerInput{
		Name: "pool", Type: apigwdriver.AuthorizerCognito, IdentitySource: "method.request.header.Authorization",
		ProviderARNs: []string{"arn:aws:cognito-idp:us-east-1:123456789012:userpool/us-east-1_abc"},
	})
	check(err)

	lambdaAuth, err := gw.CreateAuthorizer(ctx, api.ID, &apigwdriver.CreateAuthorizerInput{
		Name: "fn", Type: apigwdriver.AuthorizerToken, IdentitySource: "method.request.header.Authorization",
		AuthorizerURI: "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" +
			"arn:aws:lambda:us-east-1:123456789012:function:authz/invocations",
	})
	check(err)

	for part, in := range map[string]apigwdriver.PutMethodInput{
		"iam":     {AuthorizationType: "AWS_IAM"},
		"admin":   {AuthorizationType: "AWS_IAM"},
		"open":    {AuthorizationType: "NONE"},
		"cognito": {AuthorizationType: "COGNITO_USER_POOLS", AuthorizerID: pool.ID},
		"custom":  {AuthorizationType: "CUSTOM", AuthorizerID: lambdaAuth.ID},
	} {
		res, err := gw.CreateResource(ctx, api.ID, api.RootResourceID, part)
		check(err)

		_, err = gw.PutMethod(ctx, api.ID, res.ID, "GET", in)
		check(err)

		_, err = gw.PutIntegration(ctx, api.ID, res.ID, "GET", apigwdriver.PutIntegrationInput{
			Type: apigwdriver.IntegrationMock, RequestTemplates: map[string]string{"application/json": `{"statusCode":200}`},
		})
		check(err)

		_, err = gw.PutMethodResponse(ctx, api.ID, res.ID, "GET", "200", apigwdriver.PutMethodResponseInput{})
		check(err)

		_, err = gw.PutIntegrationResponse(ctx, api.ID, res.ID, "GET", "200", apigwdriver.PutIntegrationResponseInput{})
		check(err)
	}

	_, err = gw.CreateDeployment(ctx, api.ID, apigwdriver.CreateDeploymentInput{StageName: "prod"})
	check(err)

	_, err = gw.CreateDomainName(ctx, &apigwdriver.CreateDomainNameInput{
		DomainName: iamAuthDomain, CertificateARN: "arn:aws:acm:us-east-1:123456789012:certificate/c",
	})
	check(err)

	_, err = gw.CreateBasePathMapping(ctx, iamAuthDomain, apigwdriver.BasePathMapping{RestAPIID: api.ID, Stage: "prod"})
	check(err)

	return api.ID
}

// invokeForms are the three ways to address resource of the API's prod stage.
func invokeForms(apiID, resource string) map[string]sreq {
	return map[string]sreq{
		"path":   {method: http.MethodGet, path: "/restapis/" + apiID + "/prod/_user_request_/" + resource, service: "execute-api"},
		"host":   {method: http.MethodGet, path: "/prod/" + resource, host: apiID + ".execute-api.us-east-1.amazonaws.com", service: "execute-api"},
		"domain": {method: http.MethodGet, path: "/" + resource, host: iamAuthDomain, service: "execute-api"},
	}
}

func unsignedInvoke(t *testing.T, ts *httptest.Server, rq sreq, header map[string]string) (int, string) {
	t.Helper()

	return doRaw(t, ts, rawReq{method: rq.method, path: rq.path, host: rq.host, header: header})
}

func TestIAMMethodNeedsASignature(t *testing.T) {
	ts, cloud := enforcedServer(t)
	apiID := iamAuthAPI(t, cloud)
	creds := userWithPolicy(t, cloud, "invoker", allow("execute-api:Invoke"))

	wrongSecret := creds
	wrongSecret.SecretAccessKey = "wrong"

	for form, rq := range invokeForms(apiID, "iam") {
		status, body := unsignedInvoke(t, ts, rq, nil)
		if status != http.StatusForbidden || body != `{"message":"Missing Authentication Token"}` {
			t.Errorf("%s unsigned: %d %s", form, status, body)
		}

		for _, auth := range []string{"Bearer x", "AWS4-HMAC-SHA256 junk"} {
			if status, body := unsignedInvoke(t, ts, rq, map[string]string{"Authorization": auth}); status != http.StatusForbidden {
				t.Errorf("%s Authorization %q: %d %s", form, auth, status, body)
			}
		}

		if status, body := doSigned(t, ts, wrongSecret, rq); status != http.StatusForbidden || !strings.Contains(body, "signature we calculated") {
			t.Errorf("%s wrong secret: %d %s", form, status, body)
		}

		unknown := aws.Credentials{AccessKeyID: "AKIAUNKNOWN000000000", SecretAccessKey: "x"}
		if status, body := doSigned(t, ts, unknown, rq); status != http.StatusForbidden {
			t.Errorf("%s unknown key: %d %s", form, status, body)
		}

		if status, body := doSigned(t, ts, creds, rq); status != http.StatusOK {
			t.Errorf("%s signed: %d %s", form, status, body)
		}
	}
}

func TestIAMMethodAcceptsAPresignedURL(t *testing.T) {
	ts, cloud := enforcedServer(t)
	apiID := iamAuthAPI(t, cloud)
	url := ts.URL + invokeForms(apiID, "iam")["path"].path + "?X-Amz-Expires=300"
	noBody := sha256.Sum256(nil)

	for action, want := range map[string]int{"execute-api:Invoke": http.StatusOK, "s3:*": http.StatusForbidden} {
		creds := userWithPolicy(t, cloud, strings.ReplaceAll(strings.Trim(action, ":*"), ":", "-"), allow(action))

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}

		signed, _, err := v4.NewSigner().PresignHTTP(req.Context(), creds, req, hex.EncodeToString(noBody[:]),
			"execute-api", "us-east-1", time.Now())
		if err != nil {
			t.Fatal(err)
		}

		path := strings.TrimPrefix(signed, ts.URL)
		if status, body := doRaw(t, ts, rawReq{method: http.MethodGet, path: path}); status != want {
			t.Errorf("%s: %d %s, want %d", action, status, body, want)
		}

		tampered := path[:len(path)-1] + "x"
		if status, body := doRaw(t, ts, rawReq{method: http.MethodGet, path: tampered}); status != http.StatusForbidden {
			t.Errorf("%s with a changed signature: %d %s", action, status, body)
		}
	}
}

func TestIAMMethodNeedsInvokePermission(t *testing.T) {
	ts, cloud := enforcedServer(t)
	apiID := iamAuthAPI(t, cloud)

	arn := "arn:aws:execute-api:us-east-1:" + defaultTestAccount + ":" + apiID + "/prod/GET/"
	stmt := func(effect, resource string) string {
		return `{"Effect":"` + effect + `","Action":"execute-api:Invoke","Resource":"` + resource + `"}`
	}
	doc := func(stmts ...string) string {
		return `{"Version":"2012-10-17","Statement":[` + strings.Join(stmts, ",") + `]}`
	}

	users := map[string]aws.Credentials{
		"none":  userWithPolicy(t, cloud, "none", allow("s3:*", "apigateway:*")),
		"exact": userWithPolicy(t, cloud, "exact", doc(stmt("Allow", arn+"iam"))),
		"deny":  userWithPolicy(t, cloud, "deny", doc(stmt("Allow", "*"), stmt("Deny", arn+"admin"))),
		"fresh": userWithPolicy(t, cloud, "fresh", ""), // no policies: unrestricted, as everywhere under EnforceAuth
	}

	for _, tc := range []struct {
		user, resource, method string
		want                   int
	}{
		{"none", "iam", "", http.StatusForbidden},
		{"exact", "iam", "", http.StatusOK},
		{"exact", "admin", "", http.StatusForbidden},
		{"deny", "iam", "", http.StatusOK},
		{"deny", "admin", "", http.StatusForbidden},
		{"deny", "admin/", "", http.StatusForbidden},
		{"deny", "/admin", "", http.StatusForbidden},
		{"deny", "%61dmin", "", http.StatusForbidden},
		{"deny", "admin", "get", http.StatusForbidden},
		{"fresh", "admin", "", http.StatusOK},
	} {
		for form, rq := range invokeForms(apiID, tc.resource) {
			if tc.method != "" {
				rq.method = tc.method
			}

			status, body := doSigned(t, ts, users[tc.user], rq)
			if status != tc.want {
				t.Errorf("%s %s %s %s: %d %s, want %d", tc.user, form, rq.method, tc.resource, status, body, tc.want)
			}

			if status == http.StatusForbidden && !strings.Contains(body, "is not authorized to perform: execute-api:Invoke on resource: "+arn) {
				t.Errorf("%s %s %s: deny message %s", tc.user, form, tc.resource, body)
			}
		}
	}
}

func TestIAMMethodAuthorizesRoleSessions(t *testing.T) {
	ts, cloud := enforcedServer(t)
	apiID := iamAuthAPI(t, cloud)
	ctx := context.Background()
	boot := stsClient(ts, userWithPolicy(t, cloud, "boot", ""))

	session := func(role, policy string) aws.Credentials {
		trust := `{"Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::` + defaultTestAccount + `:root"},"Action":"sts:AssumeRole"}]}`
		if _, err := cloud.IAM.CreateRole(ctx, iamdriver.RoleConfig{Name: role, AssumeRolePolicyDoc: trust}); err != nil {
			t.Fatal(err)
		}

		pol, err := cloud.IAM.CreatePolicy(ctx, iamdriver.PolicyConfig{Name: role, PolicyDocument: policy})
		if err != nil {
			t.Fatal(err)
		}

		if err := cloud.IAM.AttachRolePolicy(ctx, role, pol.ARN); err != nil {
			t.Fatal(err)
		}

		out, err := boot.AssumeRole(ctx, &awssts.AssumeRoleInput{
			RoleArn: aws.String("arn:aws:iam::" + defaultTestAccount + ":role/" + role), RoleSessionName: aws.String("s"),
		})
		if err != nil {
			t.Fatal(err)
		}

		return sessionCreds(out.Credentials)
	}

	can, cannot := session("can", allow("execute-api:Invoke")), session("cannot", allow("s3:*"))

	for form, rq := range invokeForms(apiID, "iam") {
		if status, body := doSigned(t, ts, can, rq); status != http.StatusOK {
			t.Errorf("%s allowed role: %d %s", form, status, body)
		}

		if status, body := doSigned(t, ts, cannot, rq); status != http.StatusForbidden {
			t.Errorf("%s role without the permission: %d %s", form, status, body)
		}
	}
}

// Methods with another authorization type never need SigV4: their own
// authorizer decides.
func TestOtherAuthorizationTypesStayUnsigned(t *testing.T) {
	ts, cloud := enforcedServer(t)
	apiID := iamAuthAPI(t, cloud)
	noInvoke := userWithPolicy(t, cloud, "noinvoke", allow("s3:*"))

	if _, err := cloud.Lambda.CreateFunction(context.Background(), sdriver.FunctionConfig{
		Name: "authz", Runtime: "python3.12", Handler: "i.h", Role: "arn:aws:iam::" + defaultTestAccount + ":role/r",
	}); err != nil {
		t.Fatal(err)
	}

	cloud.Lambda.RegisterHandler("authz", func(_ context.Context, payload []byte) ([]byte, error) {
		var ev struct{ AuthorizationToken, MethodArn string }
		if err := json.Unmarshal(payload, &ev); err != nil {
			return nil, err
		}

		return json.Marshal(map[string]any{"principalId": "u", "policyDocument": map[string]any{"Statement": []map[string]string{
			{"Effect": ev.AuthorizationToken, "Action": "execute-api:Invoke", "Resource": ev.MethodArn},
		}}})
	})

	claims, _ := json.Marshal(map[string]any{
		"iss": "https://cognito-idp.us-east-1.amazonaws.com/us-east-1_abc", "exp": time.Now().Add(time.Hour).Unix(),
	})
	token := "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".sig"

	for _, tc := range []struct {
		resource, authorization string
		want                    int
	}{
		{"open", "", http.StatusOK},
		{"cognito", token, http.StatusOK},
		{"cognito", "", http.StatusUnauthorized},
		{"custom", "Allow", http.StatusOK},
		{"custom", "Deny", http.StatusForbidden},
		{"custom", "", http.StatusUnauthorized},
	} {
		header := map[string]string{}
		if tc.authorization != "" {
			header["Authorization"] = tc.authorization
		}

		for form, rq := range invokeForms(apiID, tc.resource) {
			if status, body := unsignedInvoke(t, ts, rq, header); status != tc.want {
				t.Errorf("%s %s %q: %d %s, want %d", form, tc.resource, tc.authorization, status, body, tc.want)
			}
		}
	}

	for form, rq := range invokeForms(apiID, "open") {
		if status, body := doSigned(t, ts, noInvoke, rq); status != http.StatusOK {
			t.Errorf("%s signed call to a NONE method: %d %s", form, status, body)
		}
	}
}

func TestIAMMethodIsOpenWithoutEnforceAuth(t *testing.T) {
	cloud := cloudemu.NewAWS()

	ts := httptest.NewServer(New(DriversFrom(cloud)))
	defer ts.Close()

	apiID := iamAuthAPI(t, cloud)

	for form, rq := range invokeForms(apiID, "iam") {
		if status, body := unsignedInvoke(t, ts, rq, nil); status != http.StatusOK {
			t.Errorf("%s: %d %s", form, status, body)
		}
	}
}
