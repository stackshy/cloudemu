package lambda_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and code of
// https://docs.aws.amazon.com/lambda/latest/api/API_Invoke.html and CommonErrors.html.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Throttled, http.StatusTooManyRequests, "TooManyRequestsException"},
		{cerrors.PermissionDenied, http.StatusForbidden, "AccessDeniedException"},
		{cerrors.Unauthenticated, http.StatusForbidden, "UnrecognizedClientException"},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServiceUnavailable"},
		{cerrors.Aborted, http.StatusPreconditionFailed, "PreconditionFailedException"},
		{cerrors.NotFound, http.StatusNotFound, "ResourceNotFoundException"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedInvoke(t, tt.code, tt.status, tt.want); err != nil {
				t.Error(err)
			}
		})
	}
}

// injectedInvoke invokes a function while every Lambda call fails with code,
// and compares what the SDK parsed.
func injectedInvoke(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "lambda"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewAWS(config.WithInterceptors(inj))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{Lambda: cloud.Lambda}))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }

	_, err := awslambda.NewFromConfig(cfg).Invoke(t.Context(), &awslambda.InvokeInput{FunctionName: aws.String("f")})

	var (
		api  smithy.APIError
		resp *awshttp.ResponseError
	)

	if !errors.As(err, &api) || !errors.As(err, &resp) {
		return fmt.Errorf("%w: %w, want an API error with a response", errInjectedShape, err)
	}

	if resp.HTTPStatusCode() != status || api.ErrorCode() != want {
		return fmt.Errorf("%w: status %d %s, want %d %s", errInjectedShape, resp.HTTPStatusCode(), api.ErrorCode(), status, want)
	}

	if api.ErrorMessage() != "injected fault" {
		return fmt.Errorf("%w: message %q", errInjectedShape, api.ErrorMessage())
	}

	return nil
}
