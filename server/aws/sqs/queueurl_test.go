package sqs_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// regionClients starts one emulator and returns its URL and a function that
// makes a client for a region, sending to the given endpoint.
func regionClients(t *testing.T) (base string, client func(region, endpoint string) *awssqs.Client) {
	t.Helper()

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{SQS: cloudemu.NewAWS().SQS}))
	t.Cleanup(ts.Close)

	return ts.URL, func(region, endpoint string) *awssqs.Client {
		return awssqs.New(awssqs.Options{
			Region:       region,
			BaseEndpoint: aws.String(endpoint),
			Credentials:  credentials.NewStaticCredentialsProvider("test", "test", ""),
		})
	}
}

// receiveBodies drains the queue and returns its message bodies.
func receiveBodies(t *testing.T, client *awssqs.Client, queueURL string) []string {
	t.Helper()

	out, err := client.ReceiveMessage(context.Background(), &awssqs.ReceiveMessageInput{
		QueueUrl: aws.String(queueURL), MaxNumberOfMessages: 10,
	})
	if err != nil {
		t.Fatalf("ReceiveMessage(%s): %v", queueURL, err)
	}

	bodies := make([]string, 0, len(out.Messages))
	for i := range out.Messages {
		bodies = append(bodies, aws.ToString(out.Messages[i].Body))
	}

	return bodies
}

// TestQueueURLPointsAtEmulator sends to the queue URL itself, the way the AWS
// SDK for JavaScript does by default (#1816).
func TestQueueURLPointsAtEmulator(t *testing.T) {
	ctx := context.Background()
	base, newClient := regionClients(t)
	client := newClient("us-east-1", base)

	dlqURL := mustCreateQueue(t, client, "jobs-dlq")
	queueURL := mustCreateQueue(t, client, "jobs")

	if want := base + "/123456789012/jobs"; queueURL != want {
		t.Fatalf("CreateQueue URL = %q, want %q", queueURL, want)
	}

	got, err := client.GetQueueUrl(ctx, &awssqs.GetQueueUrlInput{QueueName: aws.String("jobs")})
	if err != nil || aws.ToString(got.QueueUrl) != queueURL {
		t.Errorf("GetQueueUrl = %v, %v; want %q", got, err, queueURL)
	}

	list, err := client.ListQueues(ctx, &awssqs.ListQueuesInput{})
	if err != nil || !slices.Equal(list.QueueUrls, []string{queueURL, dlqURL}) {
		t.Errorf("ListQueues = %v, %v; want both queues on %s", list, err, base)
	}

	follower := newClient("us-east-1", queueURL)

	_, err = follower.SendMessage(ctx, &awssqs.SendMessageInput{QueueUrl: aws.String(queueURL), MessageBody: aws.String("hi")})
	if err != nil {
		t.Fatalf("SendMessage to the queue URL: %v", err)
	}

	if bodies := receiveBodies(t, follower, queueURL); !slices.Equal(bodies, []string{"hi"}) {
		t.Errorf("received %q, want [hi]", bodies)
	}

	_, err = client.SetQueueAttributes(ctx, &awssqs.SetQueueAttributesInput{
		QueueUrl: aws.String(queueURL),
		Attributes: map[string]string{
			string(types.QueueAttributeNameRedrivePolicy): `{"deadLetterTargetArn":"` +
				queueArn(t, client, aws.String(dlqURL)) + `","maxReceiveCount":1}`,
		},
	})
	if err != nil {
		t.Fatalf("SetQueueAttributes: %v", err)
	}

	sources, err := client.ListDeadLetterSourceQueues(ctx, &awssqs.ListDeadLetterSourceQueuesInput{QueueUrl: aws.String(dlqURL)})
	if err != nil || !slices.Equal(sources.QueueUrls, []string{queueURL}) {
		t.Errorf("ListDeadLetterSourceQueues = %v, %v; want %q", sources, err, queueURL)
	}

	if _, err = client.DeleteQueue(ctx, &awssqs.DeleteQueueInput{QueueUrl: aws.String(queueURL)}); err != nil {
		t.Errorf("DeleteQueue: %v", err)
	}
}

// TestAWSQueueURLStillResolves covers queue URLs saved before they pointed at
// the emulator, and the http form a client gets when DNS sends the AWS host to
// the emulator.
func TestAWSQueueURLStillResolves(t *testing.T) {
	base, newClient := regionClients(t)
	client := newClient("us-east-1", base)
	mustCreateQueue(t, client, "jobs")

	for _, scheme := range []string{"https", "http"} {
		_, err := client.SendMessage(context.Background(), &awssqs.SendMessageInput{
			QueueUrl:    aws.String(scheme + "://sqs.us-east-1.amazonaws.com/123456789012/jobs"),
			MessageBody: aws.String("hi"),
		})
		if err != nil {
			t.Errorf("SendMessage to the %s AWS queue URL: %v", scheme, err)
		}
	}
}

// TestQueueURLNamesNoRegion pins how a queue URL differs from an AWS one: it
// follows the region of the client that uses it, not the one that created it.
func TestQueueURLNamesNoRegion(t *testing.T) {
	ctx := context.Background()
	base, newClient := regionClients(t)
	east, west := newClient("us-east-1", base), newClient("us-west-2", base)
	queueURL := mustCreateQueue(t, west, "jobs")
	send := &awssqs.SendMessageInput{QueueUrl: aws.String(queueURL), MessageBody: aws.String("from east")}

	var notFound *types.QueueDoesNotExist
	if _, err := east.SendMessage(ctx, send); !errors.As(err, &notFound) {
		t.Fatalf("SendMessage with no us-east-1 queue = %v, want QueueDoesNotExist", err)
	}

	mustCreateQueue(t, east, "jobs")

	if _, err := east.SendMessage(ctx, send); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	if bodies := receiveBodies(t, west, queueURL); len(bodies) != 0 {
		t.Errorf("us-west-2 received %q, want nothing", bodies)
	}
}

// TestUnsignedRequestUsesDefaultRegion lists only the queues that an unsigned
// caller can reach through the URLs it gets back.
func TestUnsignedRequestUsesDefaultRegion(t *testing.T) {
	ctx := context.Background()
	base, newClient := regionClients(t)
	want := mustCreateQueue(t, newClient("us-east-1", base), "jobs")
	mustCreateQueue(t, newClient("eu-west-1", base), "jobs")
	mustCreateQueue(t, newClient("eu-west-1", base), "eu-only")

	unsigned := awssqs.New(awssqs.Options{
		Region: "eu-west-1", BaseEndpoint: aws.String(base), Credentials: aws.AnonymousCredentials{},
	})

	list, err := unsigned.ListQueues(ctx, &awssqs.ListQueuesInput{})
	if err != nil || !slices.Equal(list.QueueUrls, []string{want}) {
		t.Errorf("ListQueues = %v, %v; want only %q", list, err, want)
	}
}

// TestQueueURLWithExtraPartsIsNotFound covers URLs that end in another queue's
// name, which must not reach this one.
func TestQueueURLWithExtraPartsIsNotFound(t *testing.T) {
	base, newClient := regionClients(t)
	client := newClient("us-east-1", base)
	queueURL := mustCreateQueue(t, client, "jobs")

	for _, suffix := range []string{"?x=/other", "#/other", "/other"} {
		_, err := client.PurgeQueue(context.Background(), &awssqs.PurgeQueueInput{QueueUrl: aws.String(queueURL + suffix)})

		var notFound *types.QueueDoesNotExist
		if !errors.As(err, &notFound) {
			t.Errorf("PurgeQueue on %s = %v, want QueueDoesNotExist", suffix, err)
		}
	}
}

// TestQueueURLKeepsRegionsApart covers two queues whose URLs are the same,
// because a URL on the emulator names no region.
func TestQueueURLKeepsRegionsApart(t *testing.T) {
	ctx := context.Background()
	base, newClient := regionClients(t)

	for _, region := range []string{"us-east-1", "eu-west-1"} {
		client := newClient(region, base)
		queueURL := mustCreateQueue(t, client, "jobs")

		_, err := client.SendMessage(ctx, &awssqs.SendMessageInput{QueueUrl: aws.String(queueURL), MessageBody: aws.String(region)})
		if err != nil {
			t.Fatalf("SendMessage in %s: %v", region, err)
		}
	}

	for _, region := range []string{"us-east-1", "eu-west-1"} {
		client := newClient(region, base)

		list, err := client.ListQueues(ctx, &awssqs.ListQueuesInput{})
		if err != nil || len(list.QueueUrls) != 1 {
			t.Fatalf("ListQueues in %s = %v, %v; want one queue", region, list, err)
		}

		if bodies := receiveBodies(t, client, list.QueueUrls[0]); !slices.Equal(bodies, []string{region}) {
			t.Errorf("received %q in %s, want only its own message", bodies, region)
		}
	}
}
