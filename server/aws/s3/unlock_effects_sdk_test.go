package s3_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestUnlockEffectsSDK checks that the notification of a put is in the queue
// when the reply is there.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: cloud.S3, SQS: cloud.SQS}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true })
	queues := sqs.NewFromConfig(cfg)

	q, err := queues.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("q1")})
	require.NoError(t, err)

	attrs, err := queues.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: q.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)

	_, err = client.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("bucket1")})
	require.NoError(t, err)

	_, err = client.PutBucketNotificationConfiguration(ctx, &awss3.PutBucketNotificationConfigurationInput{
		Bucket: aws.String("bucket1"), SkipDestinationValidation: aws.Bool(true),
		NotificationConfiguration: &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			QueueArn: aws.String(attrs.Attributes["QueueArn"]), Events: []s3types.Event{s3types.EventS3ObjectCreated},
		}}},
	})
	require.NoError(t, err)

	_, err = client.PutObject(ctx, &awss3.PutObjectInput{Bucket: aws.String("bucket1"), Key: aws.String("k1"), Body: strings.NewReader("x")})
	require.NoError(t, err)

	msgs, err := queues.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: q.QueueUrl, MaxNumberOfMessages: 10})
	require.NoError(t, err)
	require.NotEmpty(t, msgs.Messages)
	require.Contains(t, *msgs.Messages[len(msgs.Messages)-1].Body, `"k1"`)
}
