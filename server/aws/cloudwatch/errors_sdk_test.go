package cloudwatch_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awscw "github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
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
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/CommonErrors.html.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Throttled, http.StatusBadRequest, "ThrottlingException"},
		{cerrors.PermissionDenied, http.StatusForbidden, "AccessDeniedException"},
		{cerrors.Unauthenticated, http.StatusForbidden, "UnrecognizedClientException"},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServiceUnavailable"},
		{cerrors.Unimplemented, http.StatusBadRequest, "UnknownOperationException"},
		{cerrors.InvalidArgument, http.StatusBadRequest, "InvalidParameterValue"},
		{cerrors.Internal, http.StatusInternalServerError, "InternalServiceError"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedPutMetricData(t, tt.code, tt.status, tt.want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// injectedPutMetricData publishes a metric while every CloudWatch call
// fails with code, and compares what the SDK parsed.
func injectedPutMetricData(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "cloudwatch"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewAWS(config.WithInterceptors(inj))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{CloudWatch: cloud.CloudWatch}))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }

	_, err := awscw.NewFromConfig(cfg).PutMetricData(t.Context(), &awscw.PutMetricDataInput{
		Namespace:  aws.String("Fault"),
		MetricData: []cwtypes.MetricDatum{{MetricName: aws.String("m"), Value: aws.Float64(1)}},
	})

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
