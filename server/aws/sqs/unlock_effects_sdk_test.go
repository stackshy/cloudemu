package sqs_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestUnlockEffectsSDK checks that the metric of a send is there when the
// reply is.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{SQS: cloud.SQS, CloudWatch: cloud.CloudWatch}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	client := awssqs.NewFromConfig(cfg)

	q, err := client.CreateQueue(ctx, &awssqs.CreateQueueInput{QueueName: aws.String("q1")})
	require.NoError(t, err)

	_, err = client.SendMessage(ctx, &awssqs.SendMessageInput{QueueUrl: q.QueueUrl, MessageBody: aws.String("hi")})
	require.NoError(t, err)

	now := time.Now()
	stats, err := cloudwatch.NewFromConfig(cfg).GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String("AWS/SQS"), MetricName: aws.String("NumberOfMessagesSent"),
		Dimensions: []cwtypes.Dimension{{Name: aws.String("QueueName"), Value: aws.String("q1")}},
		StartTime:  aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now.Add(time.Hour)), Period: aws.Int32(60),
		Statistics: []cwtypes.Statistic{cwtypes.StatisticSum},
	})
	require.NoError(t, err)
	require.NotEmpty(t, stats.Datapoints)
}
