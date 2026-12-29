package ec2_test

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestFilteredDescribeKeepsOperationName: a rule for DescribeVPCs covers a
// DescribeVpcs call with and without filters, and each is recorded once.
func TestFilteredDescribeKeepsOperationName(t *testing.T) {
	filters := []ec2types.Filter{{Name: aws.String("is-default"), Values: []string{"true"}}}

	for name, in := range map[string]*awsec2.DescribeVpcsInput{
		"without a filter": {},
		"with a filter":    {Filters: filters},
	} {
		t.Run(name, func(t *testing.T) {
			rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
			rule := inject.Rule{Operation: "DescribeVPCs"}

			cloud := cloudemu.NewAWS(config.WithInterceptors(rec, inj))
			ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
			t.Cleanup(ts.Close)

			cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
			cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }
			client := awsec2.NewFromConfig(cfg)

			rec.Reset()

			if _, err := client.DescribeVpcs(t.Context(), in); err != nil {
				t.Fatal(err)
			}

			if calls := rec.Calls(); len(calls) != 1 || calls[0].Operation != "DescribeVPCs" {
				t.Errorf("recorded %+v, want one DescribeVPCs", calls)
			}

			inj.Set(rule, cerrors.New(cerrors.Throttled, "injected fault"), inject.Always{})

			var api smithy.APIError

			_, err := client.DescribeVpcs(t.Context(), in)
			if !errors.As(err, &api) || api.ErrorMessage() != "injected fault" {
				t.Errorf("DescribeVpcs = %v, want the injected fault", err)
			}
		})
	}
}
