package apigatewayv2_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// newLimitedAPI serves a provider with chain in its interceptors and returns
// the id of an HTTP API made with the SDK. The clock moves one second before
// every request, which refills one token of a limiter that allows one request
// per second.
func newLimitedAPI(t *testing.T, chain func(config.Clock) config.Interceptor) (*httptest.Server, string) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	h := awsserver.NewFromProvider(cloudemu.NewAWS(config.WithClock(clock), config.WithInterceptors(chain(clock))))

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clock.Advance(time.Second)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}

	client := apigatewayv2.NewFromConfig(cfg, func(o *apigatewayv2.Options) { o.BaseEndpoint = aws.String(ts.URL) })

	api, err := client.CreateApi(context.Background(), &apigatewayv2.CreateApiInput{
		Name: aws.String("limited"), ProtocolType: types.ProtocolTypeHttp,
	})
	if err != nil {
		t.Fatal(err)
	}

	return ts, aws.ToString(api.ApiId)
}

// TestInvocationTakesOneToken: finding the API and invoking it is one request.
// The API has no stage, so the gateway itself answers 404.
func TestInvocationTakesOneToken(t *testing.T) {
	ts, id := newLimitedAPI(t, func(c config.Clock) config.Interceptor { return ratelimit.New(1, 1, c) })

	if status, _, body := invoke(t, ts, id, http.MethodGet, "/x", nil, ""); status != http.StatusNotFound {
		t.Fatalf("invoke = %d %s, want 404 of the gateway", status, body)
	}
}

// TestInvocationKeepsTheLookupError: a throttled lookup of the API answers 429
// from the HTTP API data plane.
func TestInvocationKeepsTheLookupError(t *testing.T) {
	inj := inject.NewInjector()
	ts, id := newLimitedAPI(t, func(config.Clock) config.Interceptor { return inj })

	inj.Set(inject.Rule{Operation: "GetAPI"}, cerrors.New(cerrors.Throttled, "injected"), inject.Always{})

	if status, _, body := invoke(t, ts, id, http.MethodGet, "/x", nil, ""); status != http.StatusTooManyRequests {
		t.Fatalf("invoke = %d %s, want 429", status, body)
	}
}
