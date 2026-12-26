package ec2_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status and code of
// https://docs.aws.amazon.com/AWSEC2/latest/APIReference/errors-overview.html.
func TestErrorsInjected(t *testing.T) {
	gap := &servetest.Gap{Issues: []string{"F1"}, Symptom: `status 500 InternalError`}

	for _, tt := range []struct {
		code   cerrors.Code
		status int
		want   string
		gap    *servetest.Gap
	}{
		{cerrors.Throttled, http.StatusServiceUnavailable, "RequestLimitExceeded", gap},
		{cerrors.PermissionDenied, http.StatusForbidden, "UnauthorizedOperation", gap},
		{cerrors.Unauthenticated, http.StatusUnauthorized, "AuthFailure", gap},
		{cerrors.Unavailable, http.StatusServiceUnavailable, "Unavailable", gap},
		{cerrors.Unimplemented, http.StatusBadRequest, "InvalidAction", nil},
		{cerrors.NotFound, http.StatusBadRequest, "InvalidVpcID.NotFound", nil},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			servetest.Expect(t, tt.gap, tt.code.String(), func() error {
				return injectedDescribeVpcs(t, tt.code, tt.status, tt.want)
			})
		})
	}
}

// injectedDescribeVpcs lists the VPCs while every VPC call fails
// with code, and compares what the SDK parsed.
func injectedDescribeVpcs(t *testing.T, code cerrors.Code, status int, want string) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "vpc"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewAWS(config.WithInterceptors(inj))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{EC2: cloud.EC2, VPC: cloud.VPC}))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }

	_, err := awsec2.NewFromConfig(cfg).DescribeVpcs(t.Context(), &awsec2.DescribeVpcsInput{})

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
