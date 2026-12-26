package aws_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestInProcessRegionsAreIsolated: a client of another region reaches its own
// state through NewFromProvider, as it does through serve.
func TestInProcessRegionsAreIsolated(t *testing.T) {
	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	t.Cleanup(ts.Close)

	gap := &servetest.Gap{Issues: []string{"D1"}, Symptom: `topic listed in us-east-1`}
	servetest.Expect(t, gap, "in-process regions", func() error { return regionsAreIsolated(t.Context(), t, ts.URL) })
}

// regionsAreIsolated creates a queue and a topic in eu-west-1 and checks that
// us-east-1 lists neither.
func regionsAreIsolated(ctx context.Context, t *testing.T, url string) error {
	t.Helper()

	ireland, virginia := regionCfg(t, url, "eu-west-1"), regionCfg(t, url, "us-east-1")

	if _, err := awssqs.NewFromConfig(ireland).CreateQueue(ctx, &awssqs.CreateQueueInput{QueueName: aws.String("jobs")}); err != nil {
		return fmt.Errorf("CreateQueue in eu-west-1: %w", err)
	}

	if _, err := awssns.NewFromConfig(ireland).CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("jobs")}); err != nil {
		return fmt.Errorf("CreateTopic in eu-west-1: %w", err)
	}

	for want, cfg := range []aws.Config{virginia, ireland} { // none in the first, one in the second
		queues, err := awssqs.NewFromConfig(cfg).ListQueues(ctx, &awssqs.ListQueuesInput{})
		if err != nil {
			return fmt.Errorf("ListQueues in %s: %w", cfg.Region, err)
		}

		if len(queues.QueueUrls) != want {
			return fmt.Errorf("queue listed in %s: %v, want %d queues", cfg.Region, queues.QueueUrls, want)
		}

		topics, err := awssns.NewFromConfig(cfg).ListTopics(ctx, &awssns.ListTopicsInput{})
		if err != nil {
			return fmt.Errorf("ListTopics in %s: %w", cfg.Region, err)
		}

		if len(topics.Topics) != want {
			return fmt.Errorf("topic listed in %s: %d topics, want %d", cfg.Region, len(topics.Topics), want)
		}
	}

	return nil
}
