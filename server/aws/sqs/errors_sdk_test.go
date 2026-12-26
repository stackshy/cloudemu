package sqs_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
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
// https://docs.aws.amazon.com/AWSSimpleQueueService/latest/APIReference/API_SendMessage.html
// and CommonErrors.html.
func TestErrorsInjected(t *testing.T) {
	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
	}{
		{cerrors.Throttled, http.StatusBadRequest, "RequestThrottled"},
		{cerrors.PermissionDenied, http.StatusBadRequest, "AccessDeniedException"},
		{cerrors.Unauthenticated, http.StatusBadRequest, "UnrecognizedClientException"},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "ServiceUnavailable"},
		{cerrors.Unimplemented, http.StatusBadRequest, "AWS.SimpleQueueService.UnsupportedOperation"},
		{cerrors.NotFound, http.StatusBadRequest, "AWS.SimpleQueueService.NonExistentQueue"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			if err := injectedSend(t, tt.code, tt.status, tt.want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// injectedSend sends a message while every SQS call fails with
// code, and compares what the SDK parsed.
func injectedSend(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "sqs"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewAWS(config.WithInterceptors(inj))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{SQS: cloud.SQS}))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }

	_, err := awssqs.NewFromConfig(cfg).SendMessage(t.Context(), &awssqs.SendMessageInput{
		QueueUrl: aws.String(ts.URL + "/000000000000/q"), MessageBody: aws.String("m"),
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
