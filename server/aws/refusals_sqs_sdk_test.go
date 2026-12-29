package aws_test

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

func TestSQSRefusals(t *testing.T) {
	create := func(name string, attrs map[string]string) refusal {
		return refusal{"create " + name, func(ctx context.Context, cfg aws.Config) error {
			_, err := sqs.NewFromConfig(cfg).CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("q"), Attributes: attrs})

			return err
		}}
	}
	// on calls do with the URL of a standard queue.
	on := func(name string, do func(ctx context.Context, c *sqs.Client, url *string) error) refusal {
		return refusal{name, func(ctx context.Context, cfg aws.Config) error {
			c := sqs.NewFromConfig(cfg)

			out, err := c.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("q")})
			if err != nil {
				return nil
			}

			return do(ctx, c, out.QueueUrl)
		}}
	}
	set := func(name string, attrs map[string]string) refusal {
		return on("set "+name, func(ctx context.Context, c *sqs.Client, url *string) error {
			_, err := c.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{QueueUrl: url, Attributes: attrs})

			return err
		})
	}
	send := func(name string, ids []string, system map[string]types.MessageSystemAttributeValue) refusal {
		return on("send batch "+name, func(ctx context.Context, c *sqs.Client, url *string) error {
			entries := make([]types.SendMessageBatchRequestEntry, 0, len(ids))
			for _, id := range ids {
				entries = append(entries, types.SendMessageBatchRequestEntry{
					Id: aws.String(id), MessageBody: aws.String("b"), MessageSystemAttributes: system,
				})
			}

			_, err := c.SendMessageBatch(ctx, &sqs.SendMessageBatchInput{QueueUrl: url, Entries: entries})

			return err
		})
	}
	eleven := []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "a"}
	repeated := []string{"e", "e"}
	number := map[string]types.MessageSystemAttributeValue{"AWSTraceHeader": {DataType: aws.String("Number"), StringValue: aws.String("1")}}
	unknown := map[string]types.MessageSystemAttributeValue{"X": {DataType: aws.String("String"), StringValue: aws.String("1")}}

	checkRefusals(t, "sqs", []refusal{
		create("unknown", map[string]string{"Nope": "1"}),
		create("fifo only", map[string]string{"ContentBasedDeduplication": "true"}),
		create("range", map[string]string{"DelaySeconds": "901"}),
		create("number", map[string]string{"VisibilityTimeout": "x"}),
		set("unknown", map[string]string{"Nope": "1"}),
		set("create only", map[string]string{"FifoQueue": "true"}),
		set("range", map[string]string{"MaximumMessageSize": "1"}),
		{"set no queue", func(ctx context.Context, cfg aws.Config) error {
			_, err := sqs.NewFromConfig(cfg).SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
				QueueUrl: aws.String("http://127.0.0.1/123456789012/none"), Attributes: map[string]string{"Nope": "1"},
			})

			return err
		}},
		{"queue url", func(ctx context.Context, cfg aws.Config) error {
			_, err := sqs.NewFromConfig(cfg).GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String("none")})

			return err
		}},
		on("send", func(ctx context.Context, c *sqs.Client, url *string) error {
			_, err := c.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: url, MessageBody: aws.String("b"), MessageSystemAttributes: number})

			return err
		}),
		send("none", nil, nil), send("eleven", eleven, nil), send("repeated", repeated, unknown),
		send("system attribute", []string{"e"}, unknown), send("system attribute type", []string{"e"}, number),
		on("delete batch repeated", func(ctx context.Context, c *sqs.Client, url *string) error {
			entries := make([]types.DeleteMessageBatchRequestEntry, 0, len(repeated))
			for _, id := range repeated {
				entries = append(entries, types.DeleteMessageBatchRequestEntry{Id: aws.String(id), ReceiptHandle: aws.String("r")})
			}

			_, err := c.DeleteMessageBatch(ctx, &sqs.DeleteMessageBatchInput{QueueUrl: url, Entries: entries})

			return err
		}),
		on("visibility batch repeated", func(ctx context.Context, c *sqs.Client, url *string) error {
			entries := make([]types.ChangeMessageVisibilityBatchRequestEntry, 0, len(repeated))
			for _, id := range repeated {
				entries = append(entries, types.ChangeMessageVisibilityBatchRequestEntry{Id: aws.String(id), ReceiptHandle: aws.String("r")})
			}

			_, err := c.ChangeMessageVisibilityBatch(ctx, &sqs.ChangeMessageVisibilityBatchInput{QueueUrl: url, Entries: entries})

			return err
		}),
	})
}
