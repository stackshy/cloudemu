package s3_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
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
// https://docs.aws.amazon.com/AmazonS3/latest/API/ErrorResponses.html.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Throttled, http.StatusServiceUnavailable, "SlowDown"},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServiceUnavailable"},
		{cerrors.Unauthenticated, http.StatusForbidden, "InvalidAccessKeyId"},
		{cerrors.Unimplemented, http.StatusNotImplemented, "NotImplemented"},
		{cerrors.Aborted, http.StatusConflict, "OperationAborted"},
		{cerrors.ResourceExhausted, http.StatusBadRequest, "TooManyBuckets"},
		{cerrors.PermissionDenied, http.StatusForbidden, "AccessDenied"},
		{cerrors.Internal, http.StatusInternalServerError, "InternalError"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedGetObject(t, tt.code, tt.status, tt.want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// injectedGetObject reads an object while every S3 call
// fails with code, and compares what the SDK parsed.
func injectedGetObject(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "s3"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewAWS(config.WithInterceptors(inj))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: cloud.S3}))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }

	_, err := awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true }).GetObject(t.Context(), &awss3.GetObjectInput{
		Bucket: aws.String("b"), Key: aws.String("k"),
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
