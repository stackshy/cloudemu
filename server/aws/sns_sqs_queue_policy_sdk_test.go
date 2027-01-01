package aws_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestE2ESNSToSQSHonorsQueuePolicyUnderEnforceAuth drives the real SDK: with
// enforcement on, a Publish succeeds but the SQS queue policy decides whether
// the message is delivered, as in real AWS.
func TestE2ESNSToSQSHonorsQueuePolicyUnderEnforceAuth(t *testing.T) {
	provider := cloudemu.NewAWS(config.WithEnforceAuth())
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{SNS: provider.SNS, SQS: provider.SQS}))
	defer ts.Close()

	cfg := sdkConfig(t, ts.URL)
	ctx := context.Background()
	snsClient, sqsClient := sns.NewFromConfig(cfg), sqs.NewFromConfig(cfg)

	topic, err := snsClient.CreateTopic(ctx, &sns.CreateTopicInput{Name: aws.String("t")})
	require.NoError(t, err)

	queue, err := sqsClient.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("q")})
	require.NoError(t, err)

	attrs, err := sqsClient.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: queue.QueueUrl, AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	require.NoError(t, err)

	queueARN := attrs.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]

	_, err = snsClient.Subscribe(ctx, &sns.SubscribeInput{TopicArn: topic.TopicArn, Protocol: aws.String("sqs"), Endpoint: aws.String(queueARN)})
	require.NoError(t, err)

	received := func() int {
		out, rerr := sqsClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: queue.QueueUrl, MaxNumberOfMessages: 10})
		require.NoError(t, rerr)

		return len(out.Messages)
	}

	_, err = snsClient.Publish(ctx, &sns.PublishInput{TopicArn: topic.TopicArn, Message: aws.String("no policy")})
	require.NoError(t, err, "publish succeeds even when delivery is denied")
	require.Zero(t, received(), "no queue policy: not delivered")

	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"sns.amazonaws.com"},` +
		`"Action":"sqs:SendMessage","Resource":"` + queueARN + `","Condition":{"ArnEquals":{"aws:SourceArn":"` + aws.ToString(topic.TopicArn) + `"}}}]}`
	_, err = sqsClient.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
		QueueUrl: queue.QueueUrl, Attributes: map[string]string{"Policy": policy},
	})
	require.NoError(t, err)

	_, err = snsClient.Publish(ctx, &sns.PublishInput{TopicArn: topic.TopicArn, Message: aws.String("allowed")})
	require.NoError(t, err)
	require.Equal(t, 1, received(), "allowing policy: delivered")
}
