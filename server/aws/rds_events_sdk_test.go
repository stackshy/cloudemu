package aws_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func rdsRig(t *testing.T, opts ...config.Option) (*rds.Client, *sns.Client, *sqs.Client, *cloudwatch.Client) {
	t.Helper()

	provider := cloudemu.NewAWS(opts...)
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{
		RDS: provider.RDS, SNS: provider.SNS, SQS: provider.SQS, CloudWatch: provider.CloudWatch,
	}))
	t.Cleanup(ts.Close)

	cfg := sdkConfig(t, ts.URL)

	return rds.NewFromConfig(cfg), sns.NewFromConfig(cfg), sqs.NewFromConfig(cfg), cloudwatch.NewFromConfig(cfg)
}

// TestSDKRDSEventSubscriptionDeliversToSQS is the real-user flow: an RDS event
// subscription on an SNS topic with an SQS subscriber receives the instance's
// lifecycle events, and DescribeEvents lists them with SourceArn.
func TestSDKRDSEventSubscriptionDeliversToSQS(t *testing.T) {
	rdsClient, snsClient, sqsClient, _ := rdsRig(t)
	ctx := context.Background()

	topic, err := snsClient.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String("rds-events")})
	require.NoError(t, err)

	queue, err := sqsClient.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("rds-events-q")})
	require.NoError(t, err)

	attrs, err := sqsClient.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: queue.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)

	_, err = snsClient.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn: topic.TopicArn, Protocol: aws.String("sqs"), Endpoint: aws.String(attrs.Attributes["QueueArn"]),
	})
	require.NoError(t, err)

	_, err = rdsClient.CreateEventSubscription(ctx, &rds.CreateEventSubscriptionInput{
		SubscriptionName: aws.String("sub"), SnsTopicArn: topic.TopicArn,
		SourceType: aws.String("db-instance"), EventCategories: []string{"creation"},
	})
	require.NoError(t, err)

	_, err = rdsClient.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("evdb"), Engine: aws.String("postgres"), DBInstanceClass: aws.String("db.t3.micro"),
		MasterUsername: aws.String("admin"), MasterUserPassword: aws.String("password123"), AllocatedStorage: aws.Int32(20),
	})
	require.NoError(t, err)

	msgs, err := sqsClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: queue.QueueUrl, MaxNumberOfMessages: 10})
	require.NoError(t, err)
	require.Len(t, msgs.Messages, 1, "only the creation-category event matches the subscription")
	require.Contains(t, aws.ToString(msgs.Messages[0].Body), "DB instance created.")

	evs, err := rdsClient.DescribeEvents(ctx, &rds.DescribeEventsInput{
		SourceType: "db-instance", SourceIdentifier: aws.String("evdb"), MaxRecords: aws.Int32(20),
	})
	require.NoError(t, err)
	require.NotEmpty(t, evs.Events)
	require.Equal(t, "DB instance created.", aws.ToString(evs.Events[0].Message))
	require.Equal(t, "arn:aws:rds:us-east-1:123456789012:db:evdb", aws.ToString(evs.Events[0].SourceArn))

	_, err = rdsClient.DescribeEvents(ctx, &rds.DescribeEventsInput{MaxRecords: aws.Int32(5)})
	require.Error(t, err, "MaxRecords below 20 is rejected")

	_, err = rdsClient.DescribeEvents(ctx, &rds.DescribeEventsInput{Duration: aws.Int32(20161)})
	require.Error(t, err)

	_, err = rdsClient.DescribeEvents(ctx, &rds.DescribeEventsInput{SourceIdentifier: aws.String("evdb")})
	require.Error(t, err, "SourceIdentifier needs SourceType")
}

// TestSDKRDSMetricsStreamOnTick checks the background tick publishes one AWS/RDS
// datapoint per minute per running instance, readable through CloudWatch.
func TestSDKRDSMetricsStreamOnTick(t *testing.T) {
	fc := config.NewFakeClock(time.Now().UTC().Truncate(time.Minute))
	provider := cloudemu.NewAWS(config.WithClock(fc))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{RDS: provider.RDS, CloudWatch: provider.CloudWatch}))
	t.Cleanup(ts.Close)

	cfg := sdkConfig(t, ts.URL)
	rdsClient, cw := rds.NewFromConfig(cfg), cloudwatch.NewFromConfig(cfg)
	ctx := context.Background()

	_, err := rdsClient.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("mdb"), Engine: aws.String("mysql"), DBInstanceClass: aws.String("db.t3.micro"),
		MasterUsername: aws.String("admin"), MasterUserPassword: aws.String("password123"), AllocatedStorage: aws.Int32(20),
	})
	require.NoError(t, err)

	for i := 0; i < 3; i++ {
		fc.Advance(time.Minute)

		for _, tk := range provider.Tickables() {
			tk.Tick(context.Background(), fc.Now())
		}
	}

	out, err := cw.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String("AWS/RDS"), MetricName: aws.String("CPUUtilization"),
		Dimensions: []cwtypes.Dimension{{Name: aws.String("DBInstanceIdentifier"), Value: aws.String("mdb")}},
		StartTime:  aws.Time(fc.Now().Add(-10 * time.Minute)), EndTime: aws.Time(fc.Now().Add(time.Minute)),
		Period: aws.Int32(60), Statistics: []cwtypes.Statistic{cwtypes.StatisticAverage},
	})
	require.NoError(t, err)
	require.Len(t, out.Datapoints, 4, "create sample plus three ticks, one minute apart")
}
