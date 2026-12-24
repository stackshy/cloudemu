package sfn_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awssfn "github.com/aws/aws-sdk-go-v2/service/sfn"
	sfntypes "github.com/aws/aws-sdk-go-v2/service/sfn/types"

	"github.com/stackshy/cloudemu/v2"
	awsprov "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
)

const sdkRole = "arn:aws:iam::123456789012:role/svc"

// newSFNEnv returns an SDK client over a full AWS provider, and the provider so
// a test can seed and read back SQS/SNS/DynamoDB directly.
func newSFNEnv(t *testing.T) (*awssfn.Client, *awsprov.Provider) {
	t.Helper()

	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{SFN: cloud.SFN}))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return awssfn.NewFromConfig(cfg, func(o *awssfn.Options) { o.BaseEndpoint = aws.String(ts.URL) }), cloud
}

func createMachineSDK(t *testing.T, c *awssfn.Client, name string, typ sfntypes.StateMachineType, def string) *string {
	t.Helper()

	out, err := c.CreateStateMachine(context.Background(), &awssfn.CreateStateMachineInput{
		Name: aws.String(name), Definition: aws.String(def), RoleArn: aws.String(sdkRole), Type: typ,
	})
	if err != nil {
		t.Fatalf("CreateStateMachine(%s): %v", name, err)
	}

	return out.StateMachineArn
}

func TestSDKServiceIntegrationChain(t *testing.T) {
	ctx := context.Background()
	c, cloud := newSFNEnv(t)

	q, err := cloud.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "chain"})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	if err = cloud.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{Name: "chain", PartitionKey: "pk"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	if _, err = cloud.SNS.CreateTopic(ctx, notifdriver.TopicConfig{Name: "chain"}); err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	child := createMachineSDK(t, c, "child", sfntypes.StateMachineTypeStandard,
		`{"StartAt":"C","States":{"C":{"Type":"Pass","Result":{"child":"done"},"End":true}}}`)

	def := `{"StartAt":"Send","States":{
	"Send":{"Type":"Task","Resource":"arn:aws:states:::sqs:sendMessage","ResultPath":"$.sqs",
		"Parameters":{"QueueUrl":"` + q.URL + `","MessageBody.$":"$.msg"},"Next":"Put"},
	"Put":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:putItem","ResultPath":"$.ddb",
		"Parameters":{"TableName":"chain","Item":{"pk":{"S":"k1"},"msg":{"S.$":"$.msg"}}},"Next":"Pub"},
	"Pub":{"Type":"Task","Resource":"arn:aws:states:::sns:publish","ResultPath":"$.sns",
		"Parameters":{"TopicArn":"arn:aws:sns:us-east-1:000000000000:chain","Message.$":"$.msg"},"Next":"Child"},
	"Child":{"Type":"Task","Resource":"arn:aws:states:::states:startExecution.sync:2","ResultPath":"$.child",
		"Parameters":{"StateMachineArn":"` + aws.ToString(child) + `","Input":{"from":"parent"}},"End":true}}}`

	sm := createMachineSDK(t, c, "chain", sfntypes.StateMachineTypeStandard, def)

	start, err := c.StartExecution(ctx, &awssfn.StartExecutionInput{
		StateMachineArn: sm, Name: aws.String("r1"), Input: aws.String(`{"msg":"hello"}`),
	})
	if err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	desc := awaitStatus(t, c, start.ExecutionArn, sfntypes.ExecutionStatusSucceeded)
	for _, want := range []string{`"MD5OfMessageBody"`, `"MessageId"`, `"Status":"SUCCEEDED"`, `"child":"done"`} {
		if !strings.Contains(aws.ToString(desc.Output), want) {
			t.Fatalf("output %s lacks %s", aws.ToString(desc.Output), want)
		}
	}

	msgs, _ := cloud.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 10})
	if len(msgs) != 1 || msgs[0].Body != "hello" {
		t.Fatalf("SQS holds %+v, want the sent message", msgs)
	}

	if item, gerr := cloud.DynamoDB.GetItem(ctx, "chain", map[string]any{"pk": "k1"}); gerr != nil || item["msg"] != "hello" {
		t.Fatalf("DynamoDB item = %v (%v), want msg=hello", item, gerr)
	}

	hist, err := c.GetExecutionHistory(ctx, &awssfn.GetExecutionHistoryInput{ExecutionArn: start.ExecutionArn})
	if err != nil {
		t.Fatalf("GetExecutionHistory: %v", err)
	}

	seen := map[sfntypes.HistoryEventType]*sfntypes.HistoryEvent{}

	for i := range hist.Events {
		if seen[hist.Events[i].Type] == nil {
			seen[hist.Events[i].Type] = &hist.Events[i]
		}
	}

	sched := seen[sfntypes.HistoryEventTypeTaskScheduled]
	if sched == nil || sched.TaskScheduledEventDetails == nil || aws.ToString(sched.TaskScheduledEventDetails.ResourceType) != "sqs" ||
		aws.ToString(sched.TaskScheduledEventDetails.Resource) != "sendMessage" {
		t.Fatalf("TaskScheduled event = %+v", sched)
	}
}

func TestSDKWaitForTaskTokenAndTokenErrors(t *testing.T) {
	ctx := context.Background()
	c, cloud := newSFNEnv(t)

	q, _ := cloud.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "cb"})

	sm := createMachineSDK(t, c, "cb", sfntypes.StateMachineTypeStandard, `{"StartAt":"W","States":{"W":{"Type":"Task",
		"Resource":"arn:aws:states:::sqs:sendMessage.waitForTaskToken","TimeoutSeconds":30,
		"Parameters":{"QueueUrl":"`+q.URL+`","MessageBody.$":"$$.Task.Token"},"End":true}}}`)

	start, err := c.StartExecution(ctx, &awssfn.StartExecutionInput{StateMachineArn: sm})
	if err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	var token string

	for deadline := time.Now().Add(5 * time.Second); token == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if msgs, _ := cloud.SQS.ReceiveMessages(ctx, mqdriver.ReceiveMessageInput{QueueURL: q.URL, MaxMessages: 1}); len(msgs) > 0 {
			token = msgs[0].Body
		}
	}

	if token == "" {
		t.Fatal("no callback token delivered to SQS")
	}

	var invalidToken *sfntypes.InvalidToken
	if _, err = c.SendTaskSuccess(ctx, &awssfn.SendTaskSuccessInput{TaskToken: aws.String("junk"), Output: aws.String(`{}`)}); !errors.As(err, &invalidToken) {
		t.Fatalf("malformed token = %v, want InvalidToken", err)
	}

	var doesNotExist *sfntypes.TaskDoesNotExist
	if _, err = c.SendTaskHeartbeat(ctx, &awssfn.SendTaskHeartbeatInput{TaskToken: aws.String(token[:30] + "nope")}); !errors.As(err, &doesNotExist) {
		t.Fatalf("unknown token = %v, want TaskDoesNotExist", err)
	}

	var invalidOutput *sfntypes.InvalidOutput
	if _, err = c.SendTaskSuccess(ctx, &awssfn.SendTaskSuccessInput{TaskToken: aws.String(token), Output: aws.String(`nope`)}); !errors.As(err, &invalidOutput) {
		t.Fatalf("bad output = %v, want InvalidOutput", err)
	}

	if _, err = c.SendTaskSuccess(ctx, &awssfn.SendTaskSuccessInput{TaskToken: aws.String(token), Output: aws.String(`{"ok":1}`)}); err != nil {
		t.Fatalf("SendTaskSuccess: %v", err)
	}

	if desc := awaitStatus(t, c, start.ExecutionArn, sfntypes.ExecutionStatusSucceeded); aws.ToString(desc.Output) != `{"ok":1}` {
		t.Fatalf("output = %s", aws.ToString(desc.Output))
	}

	var timedOut *sfntypes.TaskTimedOut
	if _, err = c.SendTaskFailure(ctx, &awssfn.SendTaskFailureInput{TaskToken: aws.String(token)}); !errors.As(err, &timedOut) {
		t.Fatalf("answering a closed token = %v, want TaskTimedOut", err)
	}
}

func TestSDKActivityWorkerFailure(t *testing.T) {
	ctx := context.Background()
	c, _ := newSFNEnv(t)

	act, _ := c.CreateActivity(ctx, &awssfn.CreateActivityInput{Name: aws.String("w")})
	sm := createMachineSDK(t, c, "act", sfntypes.StateMachineTypeStandard, `{"StartAt":"W","States":{"W":{"Type":"Task","Resource":"`+
		aws.ToString(act.ActivityArn)+`","HeartbeatSeconds":30,"End":true}}}`)

	start, err := c.StartExecution(ctx, &awssfn.StartExecutionInput{StateMachineArn: sm, Input: aws.String(`{"a":1}`)})
	if err != nil {
		t.Fatalf("StartExecution: %v", err)
	}

	task, err := c.GetActivityTask(ctx, &awssfn.GetActivityTaskInput{ActivityArn: act.ActivityArn, WorkerName: aws.String("w1")})
	if err != nil || aws.ToString(task.Input) != `{"a":1}` {
		t.Fatalf("GetActivityTask = %+v (%v)", task, err)
	}

	if _, err = c.SendTaskHeartbeat(ctx, &awssfn.SendTaskHeartbeatInput{TaskToken: task.TaskToken}); err != nil {
		t.Fatalf("SendTaskHeartbeat: %v", err)
	}

	if _, err = c.SendTaskFailure(ctx, &awssfn.SendTaskFailureInput{
		TaskToken: task.TaskToken, Error: aws.String("WorkerError"), Cause: aws.String("disk full"),
	}); err != nil {
		t.Fatalf("SendTaskFailure: %v", err)
	}

	desc := awaitStatus(t, c, start.ExecutionArn, sfntypes.ExecutionStatusFailed)
	if aws.ToString(desc.Error) != "WorkerError" || aws.ToString(desc.Cause) != "disk full" {
		t.Fatalf("execution error = %s / %s", aws.ToString(desc.Error), aws.ToString(desc.Cause))
	}
}

func TestSDKStartSyncExecutionOnStandard(t *testing.T) {
	ctx := context.Background()
	c, _ := newSFNEnv(t)
	sm := createMachineSDK(t, c, "std", sfntypes.StateMachineTypeStandard, definition)

	_, err := c.StartSyncExecution(ctx, &awssfn.StartSyncExecutionInput{StateMachineArn: sm}, syncOpts)

	var notSupported *sfntypes.StateMachineTypeNotSupported
	if !errors.As(err, &notSupported) {
		t.Fatalf("StartSyncExecution on STANDARD = %v, want StateMachineTypeNotSupported", err)
	}
}
