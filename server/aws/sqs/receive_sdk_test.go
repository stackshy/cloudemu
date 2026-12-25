package sqs_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// receiveResult is what the waiting ReceiveMessage returned.
type receiveResult struct {
	out *awssqs.ReceiveMessageOutput
	err error
}

// newScopedSDKClient serves SQS with every request in a write scope of gate,
// the way serve runs each request. entered gets a value when a
// ReceiveMessage request has entered its scope.
func newScopedSDKClient(t *testing.T, gate *snapshot.Gate, entered chan<- struct{}) *awssqs.Client {
	t.Helper()

	cloud := cloudemu.NewAWS(config.WithStateGate(gate))
	h := awsserver.New(awsserver.Drivers{SQS: cloud.SQS})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, exit := gate.EnterContext(r.Context(), "request")
		defer exit()

		if r.Header.Get("X-Amz-Target") == "AmazonSQS.ReceiveMessage" {
			entered <- struct{}{}
		}

		h.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(t.Context(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return awssqs.NewFromConfig(cfg, func(o *awssqs.Options) { o.BaseEndpoint = aws.String(ts.URL) })
}

// A 20 s ReceiveMessage parks its request's write scope while it waits, and
// returns a message sent during the wait at once.
func TestReceiveLongPollReturnsOnMessage(t *testing.T) {
	gate := snapshot.NewGate(config.RealClock{})
	entered := make(chan struct{}, 1)
	client := newScopedSDKClient(t, gate, entered)

	q, err := client.CreateQueue(t.Context(), &awssqs.CreateQueueInput{QueueName: aws.String("long-poll-wire")})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	done := make(chan receiveResult, 1)

	go func() {
		out, rerr := client.ReceiveMessage(context.WithoutCancel(t.Context()), &awssqs.ReceiveMessageInput{
			QueueUrl: q.QueueUrl, MaxNumberOfMessages: 1, WaitTimeSeconds: 20,
		})
		done <- receiveResult{out: out, err: rerr}
	}()

	<-entered
	waitReceiveParked(t, gate, done)

	start := time.Now()

	if _, err := client.SendMessage(t.Context(), &awssqs.SendMessageInput{QueueUrl: q.QueueUrl, MessageBody: aws.String("wake")}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("ReceiveMessage: %v", r.err)
		}

		if len(r.out.Messages) != 1 || aws.ToString(r.out.Messages[0].Body) != "wake" {
			t.Fatalf("ReceiveMessage got %d messages, want the one sent during the wait", len(r.out.Messages))
		}

		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("ReceiveMessage returned %s after the send, want at once", elapsed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ReceiveMessage did not return the message sent during the wait")
	}
}

// waitReceiveParked waits until the receive that entered its scope lists no
// writer: it has parked in the long poll.
func waitReceiveParked(t *testing.T, gate *snapshot.Gate, done <-chan receiveResult) {
	t.Helper()

	for deadline := time.Now().Add(2 * time.Second); len(gate.Writers()) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the waiting receive still holds its write scope: %+v", gate.Writers())
		}
	}

	select {
	case r := <-done:
		t.Fatalf("ReceiveMessage returned before any send: %+v, %v", r.out, r.err)
	default:
	}
}
