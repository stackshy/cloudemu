package glue_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awseb "github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	awsglue "github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestUnlockEffectsSDK checks that the Started event of a crawl reached the
// rule's queue when the reply is there.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{Glue: cloud.Glue, EventBridge: cloud.EventBridge, SQS: cloud.SQS}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	client, bus, queues := awsglue.NewFromConfig(cfg), awseb.NewFromConfig(cfg), sqs.NewFromConfig(cfg)

	q, err := queues.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("q1")})
	require.NoError(t, err)

	_, err = bus.PutRule(ctx, &awseb.PutRuleInput{Name: aws.String("r"), EventPattern: aws.String(`{"source":["aws.glue"]}`)})
	require.NoError(t, err)

	_, err = bus.PutTargets(ctx, &awseb.PutTargetsInput{
		Rule: aws.String("r"), Targets: []ebtypes.Target{{Id: aws.String("1"), Arn: aws.String("arn:aws:sqs:us-east-1:123456789012:q1")}},
	})
	require.NoError(t, err)

	_, err = client.CreateCrawler(ctx, &awsglue.CreateCrawlerInput{
		Name: aws.String("c"), Role: aws.String("r"), DatabaseName: aws.String("db"),
		Targets: &gluetypes.CrawlerTargets{S3Targets: []gluetypes.S3Target{{Path: aws.String("s3://b/p")}}},
	})
	require.NoError(t, err)

	_, err = client.StartCrawler(ctx, &awsglue.StartCrawlerInput{Name: aws.String("c")})
	require.NoError(t, err)

	msgs, err := queues.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: q.QueueUrl})
	require.NoError(t, err)
	require.Len(t, msgs.Messages, 1)
	require.Contains(t, *msgs.Messages[0].Body, "Crawler Started")

	got, err := client.GetCrawler(ctx, &awsglue.GetCrawlerInput{Name: aws.String("c")})
	require.NoError(t, err)
	require.Equal(t, gluetypes.CrawlerStateReady, got.Crawler.State)
}
