package route53_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53 "github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
)

// TestSDKGetHealthCheckCount proves the count endpoint is routed, starts at
// zero, and follows creates and deletes.
func TestSDKGetHealthCheckCount(t *testing.T) {
	client := newRoute53Client(t)
	ctx := context.Background()

	count := func() int64 {
		t.Helper()

		out, err := client.GetHealthCheckCount(ctx, &awsr53.GetHealthCheckCountInput{})
		if err != nil {
			t.Fatalf("GetHealthCheckCount: %v", err)
		}

		return aws.ToInt64(out.HealthCheckCount)
	}

	create := func(ref, ip string) *string {
		t.Helper()

		out, err := client.CreateHealthCheck(ctx, &awsr53.CreateHealthCheckInput{
			CallerReference: aws.String(ref),
			HealthCheckConfig: &r53types.HealthCheckConfig{
				IPAddress: aws.String(ip),
				Port:      aws.Int32(80),
				Type:      r53types.HealthCheckTypeHttp,
			},
		})
		if err != nil {
			t.Fatalf("CreateHealthCheck: %v", err)
		}

		return out.HealthCheck.Id
	}

	if got := count(); got != 0 {
		t.Fatalf("HealthCheckCount = %d on an account with no health checks, want 0", got)
	}

	first := create("count-a", "192.0.2.1")
	create("count-b", "192.0.2.2")

	if got := count(); got != 2 {
		t.Errorf("HealthCheckCount = %d after two creates, want 2", got)
	}

	if _, err := client.DeleteHealthCheck(ctx, &awsr53.DeleteHealthCheckInput{HealthCheckId: first}); err != nil {
		t.Fatalf("DeleteHealthCheck: %v", err)
	}

	if got := count(); got != 1 {
		t.Errorf("HealthCheckCount = %d after a delete, want 1", got)
	}
}
