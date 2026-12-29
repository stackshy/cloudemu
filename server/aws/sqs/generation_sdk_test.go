package sqs_test

import (
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestGenerationMovesOnWireWrite: a queue, a message and a delete over the SDK
// move the generation, so the next save writes them; a list does not.
func TestGenerationMovesOnWireWrite(t *testing.T) {
	cloud := cloudemu.NewAWS()

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{SQS: cloud.SQS}))
	t.Cleanup(ts.Close)

	client := awssqs.New(awssqs.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL),
		Credentials: sdkconfig.AWS("", "", "test", "test", "").Credentials,
	})

	var url *string

	err := snapshottest.MovesOnWrites(cloud.SQS,
		snapshottest.Call{Name: "CreateQueue", Do: func() error {
			out, err := client.CreateQueue(t.Context(), &awssqs.CreateQueueInput{QueueName: aws.String("q")})
			if err == nil {
				url = out.QueueUrl
			}

			return err
		}},
		snapshottest.Call{Name: "ListQueues", Do: func() error {
			_, err := client.ListQueues(t.Context(), &awssqs.ListQueuesInput{})

			return err
		}, Read: true},
		snapshottest.Call{Name: "SendMessage", Do: func() error {
			_, err := client.SendMessage(t.Context(), &awssqs.SendMessageInput{QueueUrl: url, MessageBody: aws.String("m")})

			return err
		}},
		snapshottest.Call{Name: "DeleteQueue", Do: func() error {
			_, err := client.DeleteQueue(t.Context(), &awssqs.DeleteQueueInput{QueueUrl: url})

			return err
		}},
	)
	if err != nil {
		t.Error(err)
	}
}
