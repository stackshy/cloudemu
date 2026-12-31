package lambda_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awslambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// TestSDKOnSuccessRecordCountsOneAttempt: a function that works at once is
// reported to its OnSuccess destination with one attempt.
func TestSDKOnSuccessRecordCountsOneAttempt(t *testing.T) {
	client, cloud := newSDKClient(t)
	ctx := t.Context()

	queue, err := cloud.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "done"})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	if _, err = client.CreateFunction(ctx, &awslambda.CreateFunctionInput{
		FunctionName: aws.String("works"),
		Runtime:      lambdatypes.RuntimePython312,
		Role:         aws.String("arn:aws:iam::000000000000:role/test"),
		Handler:      aws.String("index.handler"),
		Code:         &lambdatypes.FunctionCode{ZipFile: []byte("z")},
	}); err != nil {
		t.Fatalf("CreateFunction: %v", err)
	}

	cloud.Lambda.RegisterHandler("works", func(_ context.Context, in []byte) ([]byte, error) { return in, nil })

	if _, err = client.PutFunctionEventInvokeConfig(ctx, &awslambda.PutFunctionEventInvokeConfigInput{
		FunctionName:      aws.String("works"),
		DestinationConfig: &lambdatypes.DestinationConfig{OnSuccess: &lambdatypes.OnSuccess{Destination: aws.String(queue.ARN)}},
	}); err != nil {
		t.Fatalf("PutFunctionEventInvokeConfig: %v", err)
	}

	if _, err = client.Invoke(ctx, &awslambda.InvokeInput{
		FunctionName: aws.String("works"), InvocationType: lambdatypes.InvocationTypeEvent, Payload: []byte(`{}`),
	}); err != nil {
		t.Fatalf("Invoke: %v", err)
	}

	var msgs []mqdriver.Message

	for deadline := time.Now().Add(10 * time.Second); len(msgs) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if msgs, err = cloud.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: queue.URL, MaxMessages: 1}); err != nil {
			t.Fatalf("ReceiveMessages: %v", err)
		}
	}

	if len(msgs) != 1 {
		t.Fatal("no record in the OnSuccess queue")
	}

	var record struct {
		RequestContext struct {
			Condition              string `json:"condition"`
			ApproximateInvokeCount int    `json:"approximateInvokeCount"`
		} `json:"requestContext"`
	}

	if err = json.Unmarshal([]byte(msgs[0].Body), &record); err != nil {
		t.Fatalf("record %q: %v", msgs[0].Body, err)
	}

	if got := record.RequestContext; got.Condition != "Success" || got.ApproximateInvokeCount != 1 {
		t.Errorf("requestContext = %+v, want Success after 1 attempt", got)
	}
}
