package apigatewayv2_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/smithy-go"
)

const (
	testIssuer    = "https://cognito-idp.us-east-1.amazonaws.com/us-east-1_abc"
	testLambdaURI = "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" +
		"arn:aws:lambda:us-east-1:000000000000:function:auth/invocations"
	wsHeaderSource = "route.request.header.Auth"
)

func newSDK(t *testing.T) *apigatewayv2.Client {
	t.Helper()

	ts := newE2E(t)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatal(err)
	}

	return apigatewayv2.NewFromConfig(cfg, func(o *apigatewayv2.Options) { o.BaseEndpoint = aws.String(ts.URL) })
}

func sdkAPI(t *testing.T, c *apigatewayv2.Client, protocol types.ProtocolType) string {
	t.Helper()

	in := &apigatewayv2.CreateApiInput{Name: aws.String("a"), ProtocolType: protocol}
	if protocol == types.ProtocolTypeWebsocket {
		in.RouteSelectionExpression = aws.String("$request.body.action")
	}

	out, err := c.CreateApi(context.Background(), in)
	if err != nil {
		t.Fatalf("CreateApi: %v", err)
	}

	return aws.ToString(out.ApiId)
}

func jwtInput(apiID string) *apigatewayv2.CreateAuthorizerInput {
	return &apigatewayv2.CreateAuthorizerInput{
		ApiId: aws.String(apiID), Name: aws.String("jwt"), AuthorizerType: types.AuthorizerTypeJwt,
		IdentitySource: []string{"$request.header.Authorization"},
		JwtConfiguration: &types.JWTConfiguration{
			Audience: []string{"app"}, Issuer: aws.String(testIssuer),
		},
	}
}

func requestInput(apiID string) *apigatewayv2.CreateAuthorizerInput {
	return &apigatewayv2.CreateAuthorizerInput{
		ApiId: aws.String(apiID), Name: aws.String("lambda"), AuthorizerType: types.AuthorizerTypeRequest,
		AuthorizerUri:                  aws.String(testLambdaURI),
		AuthorizerPayloadFormatVersion: aws.String("2.0"),
		EnableSimpleResponses:          aws.Bool(true),
		IdentitySource:                 []string{"$request.header.Auth"},
	}
}

func TestSDKAuthorizerJWTLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	created, err := c.CreateAuthorizer(ctx, jwtInput(apiID))
	if err != nil {
		t.Fatalf("CreateAuthorizer: %v", err)
	}

	id := aws.ToString(created.AuthorizerId)
	if id == "" || created.AuthorizerType != types.AuthorizerTypeJwt ||
		aws.ToString(created.JwtConfiguration.Issuer) != testIssuer || created.JwtConfiguration.Audience[0] != "app" ||
		created.IdentitySource[0] != "$request.header.Authorization" {
		t.Fatalf("unexpected authorizer: %+v", created)
	}

	got, err := c.GetAuthorizer(ctx, &apigatewayv2.GetAuthorizerInput{ApiId: aws.String(apiID), AuthorizerId: aws.String(id)})
	if err != nil || aws.ToString(got.Name) != "jwt" {
		t.Fatalf("GetAuthorizer: %v %+v", err, got)
	}

	upd, err := c.UpdateAuthorizer(ctx, &apigatewayv2.UpdateAuthorizerInput{
		ApiId: aws.String(apiID), AuthorizerId: aws.String(id),
		JwtConfiguration: &types.JWTConfiguration{Audience: []string{"app2", "app3"}, Issuer: aws.String(testIssuer)},
	})
	if err != nil || len(upd.JwtConfiguration.Audience) != 2 || aws.ToString(upd.Name) != "jwt" {
		t.Fatalf("UpdateAuthorizer: %v %+v", err, upd)
	}

	if _, err = c.DeleteAuthorizer(ctx, &apigatewayv2.DeleteAuthorizerInput{
		ApiId: aws.String(apiID), AuthorizerId: aws.String(id),
	}); err != nil {
		t.Fatalf("DeleteAuthorizer: %v", err)
	}

	_, err = c.GetAuthorizer(ctx, &apigatewayv2.GetAuthorizerInput{ApiId: aws.String(apiID), AuthorizerId: aws.String(id)})

	var nf *types.NotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("Get after delete = %v, want NotFoundException", err)
	}
}

func TestSDKAuthorizerRequestDefaults(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	az, err := c.CreateAuthorizer(ctx, requestInput(apiID))
	if err != nil {
		t.Fatalf("CreateAuthorizer: %v", err)
	}

	if aws.ToInt32(az.AuthorizerResultTtlInSeconds) != 300 || !aws.ToBool(az.EnableSimpleResponses) ||
		aws.ToString(az.AuthorizerPayloadFormatVersion) != "2.0" || aws.ToString(az.AuthorizerUri) != testLambdaURI {
		t.Fatalf("unexpected REQUEST authorizer: %+v", az)
	}

	in := requestInput(apiID)
	in.Name = aws.String("nocache")
	in.AuthorizerResultTtlInSeconds = aws.Int32(0)

	az, err = c.CreateAuthorizer(ctx, in)
	if err != nil || az.AuthorizerResultTtlInSeconds == nil || *az.AuthorizerResultTtlInSeconds != 0 {
		t.Fatalf("explicit zero TTL: %v %+v", err, az)
	}
}

func TestSDKAuthorizerValidation(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	httpAPI := sdkAPI(t, c, types.ProtocolTypeHttp)
	wsAPI := sdkAPI(t, c, types.ProtocolTypeWebsocket)

	mutate := func(base *apigatewayv2.CreateAuthorizerInput, f func(*apigatewayv2.CreateAuthorizerInput)) *apigatewayv2.CreateAuthorizerInput {
		f(base)

		return base
	}

	cases := []struct {
		name string
		in   *apigatewayv2.CreateAuthorizerInput
	}{
		{"jwt without config", mutate(jwtInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) { i.JwtConfiguration = nil })},
		{"jwt with two identity sources", mutate(jwtInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.IdentitySource = []string{"$request.header.A", "$request.header.B"}
		})},
		{"jwt non-https issuer", mutate(jwtInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.JwtConfiguration.Issuer = aws.String("issuer")
		})},
		{"jwt on websocket", mutate(jwtInput(wsAPI), func(i *apigatewayv2.CreateAuthorizerInput) {})},
		{"request without uri", mutate(requestInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) { i.AuthorizerUri = nil })},
		{"request bad uri", mutate(requestInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.AuthorizerUri = aws.String("arn:aws:lambda:us-east-1:000000000000:function:f")
		})},
		{"http request without payload format", mutate(requestInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.AuthorizerPayloadFormatVersion = nil
		})},
		{"simple responses need 2.0", mutate(requestInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.AuthorizerPayloadFormatVersion = aws.String("1.0")
		})},
		{"ttl too large", mutate(requestInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.AuthorizerResultTtlInSeconds = aws.Int32(3601)
		})},
		{"request with jwt config", mutate(requestInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.JwtConfiguration = &types.JWTConfiguration{Issuer: aws.String(testIssuer), Audience: []string{"a"}}
		})},
		{"ws identity source wrong syntax", mutate(requestInput(wsAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.EnableSimpleResponses, i.AuthorizerPayloadFormatVersion = nil, nil
		})},
		{"ws payload format", mutate(requestInput(wsAPI), func(i *apigatewayv2.CreateAuthorizerInput) {
			i.IdentitySource = []string{wsHeaderSource}
		})},
		{"empty name", mutate(jwtInput(httpAPI), func(i *apigatewayv2.CreateAuthorizerInput) { i.Name = aws.String("") })},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.CreateAuthorizer(ctx, tc.in)

			var br *types.BadRequestException
			if !errors.As(err, &br) {
				t.Fatalf("err = %v, want BadRequestException", err)
			}
		})
	}

	ok := requestInput(wsAPI)
	ok.EnableSimpleResponses, ok.AuthorizerPayloadFormatVersion = nil, nil
	ok.IdentitySource = []string{wsHeaderSource}

	if _, err := c.CreateAuthorizer(ctx, ok); err != nil {
		t.Fatalf("valid websocket REQUEST authorizer: %v", err)
	}
}

// The SDK refuses a missing IdentitySource client side, so the server rule is
// checked over raw HTTP.
func TestE2EAuthorizerJWTRequiresIdentitySource(t *testing.T) {
	ts := newE2E(t)
	base := ts.URL + "/v2/apis/" + newHTTPAPI(t, ts.URL)

	wantErr(t, http.MethodPost, base+"/authorizers",
		`{"name":"j","authorizerType":"JWT","jwtConfiguration":{"issuer":"https://i.example.com","audience":["a"]}}`,
		http.StatusBadRequest, "BadRequestException",
		"IdentitySource of a JWT authorizer must be a single header or query string expression, "+
			"for example $request.header.Authorization")
}

func TestSDKAuthorizerNotFound(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)

	var nf *types.NotFoundException

	if _, err := c.CreateAuthorizer(ctx, jwtInput("nosuchapi")); !errors.As(err, &nf) {
		t.Fatalf("create on missing api = %v, want NotFoundException", err)
	}

	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	if _, err := c.GetAuthorizer(ctx, &apigatewayv2.GetAuthorizerInput{
		ApiId: aws.String(apiID), AuthorizerId: aws.String("nope"),
	}); !errors.As(err, &nf) {
		t.Fatalf("get missing = %v, want NotFoundException", err)
	}

	if _, err := c.DeleteAuthorizer(ctx, &apigatewayv2.DeleteAuthorizerInput{
		ApiId: aws.String(apiID), AuthorizerId: aws.String("nope"),
	}); !errors.As(err, &nf) {
		t.Fatalf("delete missing = %v, want NotFoundException", err)
	}

	if _, err := c.UpdateAuthorizer(ctx, &apigatewayv2.UpdateAuthorizerInput{
		ApiId: aws.String(apiID), AuthorizerId: aws.String("nope"), Name: aws.String("x"),
	}); !errors.As(err, &nf) {
		t.Fatalf("update missing = %v, want NotFoundException", err)
	}
}

func TestSDKAuthorizerPagination(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	for range 5 {
		if _, err := c.CreateAuthorizer(ctx, jwtInput(apiID)); err != nil {
			t.Fatal(err)
		}
	}

	seen := map[string]bool{}

	var token *string

	for {
		out, err := c.GetAuthorizers(ctx, &apigatewayv2.GetAuthorizersInput{
			ApiId: aws.String(apiID), MaxResults: aws.String("2"), NextToken: token,
		})
		if err != nil {
			t.Fatal(err)
		}

		if len(out.Items) > 2 {
			t.Fatalf("page has %d items", len(out.Items))
		}

		for _, a := range out.Items {
			seen[aws.ToString(a.AuthorizerId)] = true
		}

		if token = out.NextToken; token == nil {
			break
		}
	}

	if len(seen) != 5 {
		t.Fatalf("paged %d authorizers, want 5", len(seen))
	}
}

func TestSDKRouteAuthorizerBinding(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	jwt, err := c.CreateAuthorizer(ctx, jwtInput(apiID))
	if err != nil {
		t.Fatal(err)
	}

	lambda, err := c.CreateAuthorizer(ctx, requestInput(apiID))
	if err != nil {
		t.Fatal(err)
	}

	route := func(key string, authType types.AuthorizationType, authorizerID *string) (*apigatewayv2.CreateRouteOutput, error) {
		return c.CreateRoute(ctx, &apigatewayv2.CreateRouteInput{
			ApiId: aws.String(apiID), RouteKey: aws.String(key),
			AuthorizationType: authType, AuthorizerId: authorizerID,
		})
	}

	var br *types.BadRequestException

	for name, tc := range map[string]struct {
		authType types.AuthorizationType
		id       *string
	}{
		"jwt without authorizer":      {types.AuthorizationTypeJwt, nil},
		"jwt with unknown authorizer": {types.AuthorizationTypeJwt, aws.String("nope")},
		"jwt with lambda authorizer":  {types.AuthorizationTypeJwt, lambda.AuthorizerId},
		"custom with jwt authorizer":  {types.AuthorizationTypeCustom, jwt.AuthorizerId},
		"none with authorizer":        {types.AuthorizationTypeNone, jwt.AuthorizerId},
	} {
		if _, err = route("GET /"+name[:3], tc.authType, tc.id); !errors.As(err, &br) {
			t.Fatalf("%s: err = %v, want BadRequestException", name, err)
		}
	}

	rt, err := route("GET /secure", types.AuthorizationTypeJwt, jwt.AuthorizerId)
	if err != nil || aws.ToString(rt.AuthorizerId) != aws.ToString(jwt.AuthorizerId) || rt.AuthorizationType != types.AuthorizationTypeJwt {
		t.Fatalf("jwt route: %v %+v", err, rt)
	}

	if _, err = route("GET /custom", types.AuthorizationTypeCustom, lambda.AuthorizerId); err != nil {
		t.Fatalf("custom route: %v", err)
	}

	// DeleteAuthorizer does not model ConflictException in this SDK version, so
	// the error surfaces as a generic API error carrying the code.
	var conflict smithy.APIError

	_, err = c.DeleteAuthorizer(ctx, &apigatewayv2.DeleteAuthorizerInput{ApiId: aws.String(apiID), AuthorizerId: jwt.AuthorizerId})
	if !errors.As(err, &conflict) || conflict.ErrorCode() != "ConflictException" {
		t.Fatalf("delete in-use authorizer = %v, want ConflictException", err)
	}

	_, err = c.UpdateAuthorizer(ctx, &apigatewayv2.UpdateAuthorizerInput{
		ApiId: aws.String(apiID), AuthorizerId: jwt.AuthorizerId, AuthorizerType: types.AuthorizerTypeRequest,
	})
	if err == nil {
		t.Fatal("changing the type of an in-use authorizer must fail")
	}

	if _, err = c.DeleteRoute(ctx, &apigatewayv2.DeleteRouteInput{ApiId: aws.String(apiID), RouteId: rt.RouteId}); err != nil {
		t.Fatal(err)
	}

	if _, err = c.DeleteAuthorizer(ctx, &apigatewayv2.DeleteAuthorizerInput{ApiId: aws.String(apiID), AuthorizerId: jwt.AuthorizerId}); err != nil {
		t.Fatalf("delete freed authorizer: %v", err)
	}
}

func TestSDKDeleteAPICascadesAuthorizers(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	az, err := c.CreateAuthorizer(ctx, jwtInput(apiID))
	if err != nil {
		t.Fatal(err)
	}

	if _, err = c.DeleteApi(ctx, &apigatewayv2.DeleteApiInput{ApiId: aws.String(apiID)}); err != nil {
		t.Fatal(err)
	}

	_, err = c.GetAuthorizer(ctx, &apigatewayv2.GetAuthorizerInput{ApiId: aws.String(apiID), AuthorizerId: az.AuthorizerId})

	var nf *types.NotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("get authorizer of deleted api = %v, want NotFoundException", err)
	}
}
