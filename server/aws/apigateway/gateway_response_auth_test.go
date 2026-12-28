package apigateway_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsapigw "github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestAccessDeniedGatewayResponse: an AWS_IAM method refuses a caller with the
// API's own ACCESS_DENIED gateway response, and an unsigned one with
// MISSING_AUTHENTICATION_TOKEN.
// https://docs.aws.amazon.com/apigateway/latest/developerguide/supported-gateway-response-types.html
func TestAccessDeniedGatewayResponse(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewAWS()

	d := awsserver.DriversFrom(cloud)
	d.EnforceAuth = true

	srv := httptest.NewServer(awsserver.New(d))
	t.Cleanup(srv.Close)

	key := func(user, policy string) aws.Credentials {
		t.Helper()

		if _, err := cloud.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: user}); err != nil {
			t.Fatal(err)
		}

		if policy != "" {
			pol, err := cloud.IAM.CreatePolicy(ctx, iamdriver.PolicyConfig{Name: user, PolicyDocument: policy})
			if err != nil {
				t.Fatal(err)
			}

			if err := cloud.IAM.AttachUserPolicy(ctx, user, pol.ARN); err != nil {
				t.Fatal(err)
			}
		}

		k, err := cloud.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{UserName: user})
		if err != nil {
			t.Fatal(err)
		}

		return aws.Credentials{AccessKeyID: k.AccessKeyID, SecretAccessKey: k.SecretAccessKey}
	}

	admin := key("admin", "")
	denied := key("denied", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`)

	gw := awsapigw.NewFromConfig(sdkconfig.AWS(srv.URL, "us-east-1", admin.AccessKeyID, admin.SecretAccessKey, ""))
	apiID := iamMethodAPI(t, gw)

	for kind, body := range map[apigwtypes.GatewayResponseType]string{
		apigwtypes.GatewayResponseTypeAccessDenied:               `{"custom":"denied"}`,
		apigwtypes.GatewayResponseTypeMissingAuthenticationToken: `{"custom":"missing"}`,
	} {
		if _, err := gw.PutGatewayResponse(ctx, &awsapigw.PutGatewayResponseInput{
			RestApiId: aws.String(apiID), ResponseType: kind, StatusCode: aws.String("418"),
			ResponseTemplates: map[string]string{"application/json": body},
		}); err != nil {
			t.Fatalf("PutGatewayResponse %s: %v", kind, err)
		}
	}

	if _, err := gw.CreateDeployment(ctx, &awsapigw.CreateDeploymentInput{
		RestApiId: aws.String(apiID), StageName: aws.String("prod"),
	}); err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}

	for _, tt := range []struct {
		name   string
		creds  aws.Credentials
		status int
		body   string
	}{
		{"denied", denied, http.StatusTeapot, `{"custom":"denied"}`},
		{"unsigned", aws.Credentials{}, http.StatusTeapot, `{"custom":"missing"}`},
		{"allowed", admin, http.StatusOK, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			url := srv.URL + "/restapis/" + apiID + "/prod/_user_request_/"

			if status, body := signedGet(t, url, tt.creds); status != tt.status || !strings.Contains(body, tt.body) {
				t.Errorf("GET = %d %s, want %d %s", status, body, tt.status, tt.body)
			}
		})
	}
}

// iamMethodAPI creates an API whose root GET is a MOCK method authorized by
// AWS_IAM and returns its id.
func iamMethodAPI(t *testing.T, gw *awsapigw.Client) string {
	t.Helper()

	ctx := t.Context()
	get := aws.String(http.MethodGet)

	api, err := gw.CreateRestApi(ctx, &awsapigw.CreateRestApiInput{Name: aws.String("orders")})
	if err != nil {
		t.Fatalf("CreateRestApi: %v", err)
	}

	if _, err = gw.PutMethod(ctx, &awsapigw.PutMethodInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: get, AuthorizationType: aws.String("AWS_IAM"),
	}); err != nil {
		t.Fatalf("PutMethod: %v", err)
	}

	if _, err = gw.PutIntegration(ctx, &awsapigw.PutIntegrationInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: get, Type: apigwtypes.IntegrationTypeMock,
		RequestTemplates: map[string]string{"application/json": `{"statusCode":200}`},
	}); err != nil {
		t.Fatalf("PutIntegration: %v", err)
	}

	if _, err = gw.PutMethodResponse(ctx, &awsapigw.PutMethodResponseInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: get, StatusCode: aws.String("200"),
	}); err != nil {
		t.Fatalf("PutMethodResponse: %v", err)
	}

	if _, err = gw.PutIntegrationResponse(ctx, &awsapigw.PutIntegrationResponseInput{
		RestApiId: api.Id, ResourceId: api.RootResourceId, HttpMethod: get, StatusCode: aws.String("200"),
	}); err != nil {
		t.Fatalf("PutIntegrationResponse: %v", err)
	}

	return aws.ToString(api.Id)
}

// signedGet sends a GET signed for execute-api, or unsigned when creds are
// empty.
func signedGet(t *testing.T, url string, creds aws.Credentials) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	if creds.HasKeys() {
		const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

		if err := v4.NewSigner().SignHTTP(t.Context(), creds, req, emptyHash, "execute-api", "us-east-1", time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode, string(body)
}
