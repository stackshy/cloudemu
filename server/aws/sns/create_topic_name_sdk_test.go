package sns_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	snsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sns"
	"github.com/stackshy/cloudemu/v2/server"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	snspkg "github.com/stackshy/cloudemu/v2/server/aws/sns"
)

func TestSDKSNSCreateTopicStandardNameRejectsFifoSuffix(t *testing.T) {
	const region = "us-east-1"
	clock := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	provider := snsprovider.New(config.NewOptions(config.WithClock(clock), config.WithRegion(region)))
	httpServer := httptest.NewServer(server.MustNew(servetest.OpenGates("aws", awsserver.NormalizeQueryForm), snspkg.New(provider)))
	t.Cleanup(httpServer.Close)

	client := awssns.New(awssns.Options{
		BaseEndpoint: aws.String(httpServer.URL),
		Credentials:  sdkconfig.AWS("", "", "test", "test", "").Credentials,
		Region:       region,
	})
	_, err := client.CreateTopic(context.Background(), &awssns.CreateTopicInput{
		Name: aws.String("orders.fifo"),
	})
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "InvalidParameter" {
		t.Fatalf("CreateTopic(standard .fifo name) = %v, want InvalidParameter", err)
	}
}
