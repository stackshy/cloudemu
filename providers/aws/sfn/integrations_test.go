package sfn_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	awsprov "github.com/stackshy/cloudemu/v2/providers/aws"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

const stdRole = "arn:aws:iam::000000000000:role/r"

func newAWS(t *testing.T) *awsprov.Provider {
	t.Helper()

	return awsprov.New(config.WithRegion("us-east-1"), config.WithAccountID("000000000000"))
}

// createMachine registers a state machine of the given type and returns its ARN.
func createMachine(t *testing.T, p *awsprov.Provider, name, smType, def string) string {
	t.Helper()

	arn, _, _, err := p.SFN.CreateStateMachine(context.Background(), driver.CreateStateMachineInput{
		Name: name, Definition: def, RoleArn: stdRole, Type: smType,
	})
	if err != nil {
		t.Fatalf("CreateStateMachine(%s): %v", name, err)
	}

	return arn
}

// runExpress runs an EXPRESS machine synchronously and returns the execution.
func runExpress(t *testing.T, p *awsprov.Provider, name, def, input string) *driver.Execution {
	t.Helper()

	arn := createMachine(t, p, name, driver.TypeExpress, def)

	exec, err := p.SFN.StartSyncExecution(context.Background(), driver.StartExecutionInput{
		StateMachineArn: arn, Name: "run", Input: input,
	})
	if err != nil {
		t.Fatalf("StartSyncExecution(%s): %v", name, err)
	}

	return exec
}

// startStandard starts a STANDARD execution and returns its ARN.
func startStandard(t *testing.T, p *awsprov.Provider, name, def, input string) string {
	t.Helper()

	sm := createMachine(t, p, name, driver.TypeStandard, def)

	exec, err := p.SFN.StartExecution(context.Background(), driver.StartExecutionInput{
		StateMachineArn: sm, Name: "run", Input: input,
	})
	if err != nil {
		t.Fatalf("StartExecution(%s): %v", name, err)
	}

	return exec.ARN
}

// awaitExec polls DescribeExecution until the execution reaches status.
func awaitExec(t *testing.T, p *awsprov.Provider, arn, status string) *driver.Execution {
	t.Helper()

	var got *driver.Execution

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var err error

		got, err = p.SFN.DescribeExecution(context.Background(), arn)
		if err != nil {
			t.Fatalf("DescribeExecution: %v", err)
		}

		if got.Status == status {
			return got
		}
	}

	t.Fatalf("execution never reached %s: %+v", status, got)

	return nil
}

func requireOK(t *testing.T, exec *driver.Execution) {
	t.Helper()

	if exec.Status != driver.ExecStatusSucceeded {
		t.Fatalf("status = %s error=%q cause=%q", exec.Status, exec.Error, exec.Cause)
	}
}

func outputMap(t *testing.T, exec *driver.Execution) map[string]any {
	t.Helper()

	var out map[string]any
	if err := json.Unmarshal([]byte(exec.Output), &out); err != nil {
		t.Fatalf("output %q: %v", exec.Output, err)
	}

	return out
}

func newQueue(t *testing.T, p *awsprov.Provider, name string) *mqdriver.QueueInfo {
	t.Helper()

	q, err := p.SQS.CreateQueue(context.Background(), mqdriver.QueueConfig{Name: name})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}

	return q
}

func receiveAll(t *testing.T, p *awsprov.Provider, url string) []mqdriver.Message {
	t.Helper()

	msgs, err := p.SQS.ReceiveMessages(context.Background(), mqdriver.ReceiveMessageInput{QueueURL: url, MaxMessages: 10})
	if err != nil {
		t.Fatalf("ReceiveMessages: %v", err)
	}

	return msgs
}

func TestTaskSQSSendMessage(t *testing.T) {
	p := newAWS(t)
	q := newQueue(t, p, "orders")

	def := `{"StartAt":"Send","States":{"Send":{"Type":"Task","Resource":"arn:aws:states:::sqs:sendMessage",
		"Parameters":{"QueueUrl":"` + q.URL + `","MessageBody.$":"$.body"},"End":true}}}`

	exec := runExpress(t, p, "sqs", def, `{"body":"hello"}`)
	requireOK(t, exec)

	out := outputMap(t, exec)
	if out["MessageId"] == "" || out["MessageId"] == nil || out["MD5OfMessageBody"] != "5d41402abc4b2a76b9719d911017c592" {
		t.Fatalf("output = %v, want MessageId and MD5OfMessageBody of hello", out)
	}

	msgs := receiveAll(t, p, q.URL)
	if len(msgs) != 1 || msgs[0].Body != "hello" || msgs[0].MessageID != out["MessageId"] {
		t.Fatalf("queue holds %+v, want the one message the Task sent", msgs)
	}
}

func TestTaskSQSMissingQueueIsCatchable(t *testing.T) {
	p := newAWS(t)

	def := `{"StartAt":"Send","States":{"Send":{"Type":"Task","Resource":"arn:aws:states:::sqs:sendMessage",
		"Parameters":{"QueueUrl":"http://localhost/000000000000/nope","MessageBody":"x"},
		"Catch":[{"ErrorEquals":["SQS.QueueDoesNotExistException"],"Next":"Done","ResultPath":"$.err"}],"End":true},
		"Done":{"Type":"Succeed"}}}`

	exec := runExpress(t, p, "sqs-missing", def, `{}`)
	requireOK(t, exec)

	if e, _ := outputMap(t, exec)["err"].(map[string]any); e["Error"] != "SQS.QueueDoesNotExistException" {
		t.Fatalf("caught error = %v", e)
	}
}

func TestTaskSDKSQSUsesSdkErrorPrefix(t *testing.T) {
	p := newAWS(t)

	def := `{"StartAt":"Send","States":{"Send":{"Type":"Task","Resource":"arn:aws:states:::aws-sdk:sqs:sendMessage",
		"Parameters":{"QueueUrl":"http://localhost/000000000000/nope","MessageBody":"x"},"End":true}}}`

	exec := runExpress(t, p, "sdk-sqs", def, `{}`)
	if exec.Status != driver.ExecStatusFailed || exec.Error != "Sqs.QueueDoesNotExistException" {
		t.Fatalf("execution = %s/%s, want FAILED Sqs.QueueDoesNotExistException", exec.Status, exec.Error)
	}
}

func TestTaskSNSPublishReachesSubscribedQueue(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()
	q := newQueue(t, p, "fanout")

	topic, err := p.SNS.CreateTopic(ctx, notifdriver.TopicConfig{Name: "alerts"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if _, err = p.SNS.Subscribe(ctx, notifdriver.SubscriptionConfig{TopicID: topic.Name, Protocol: "sqs", Endpoint: q.ARN}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	topicARN := "arn:aws:sns:us-east-1:000000000000:alerts"
	def := `{"StartAt":"Pub","States":{"Pub":{"Type":"Task","Resource":"arn:aws:states:::sns:publish",
		"Parameters":{"TopicArn":"` + topicARN + `","Message":"fire","Subject":"s"},"End":true}}}`

	exec := runExpress(t, p, "sns", def, `{}`)
	requireOK(t, exec)

	if outputMap(t, exec)["MessageId"] == nil {
		t.Fatalf("output = %s, want a MessageId", exec.Output)
	}

	msgs := receiveAll(t, p, q.URL)
	if len(msgs) != 1 || !strings.Contains(msgs[0].Body, "fire") {
		t.Fatalf("subscribed queue holds %+v, want the published message", msgs)
	}
}

func TestTaskSNSMissingTopic(t *testing.T) {
	p := newAWS(t)

	def := `{"StartAt":"Pub","States":{"Pub":{"Type":"Task","Resource":"arn:aws:states:::sns:publish",
		"Parameters":{"TopicArn":"arn:aws:sns:us-east-1:000000000000:ghost","Message":"m"},"End":true}}}`

	if exec := runExpress(t, p, "sns-missing", def, `{}`); exec.Error != "SNS.NotFoundException" {
		t.Fatalf("error = %q, want SNS.NotFoundException", exec.Error)
	}
}

func TestTaskDynamoDBItemLifecycle(t *testing.T) {
	p := newAWS(t)

	if err := p.DynamoDB.CreateTable(context.Background(), dbdriver.TableConfig{Name: "users", PartitionKey: "pk"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	def := `{"StartAt":"Put","States":{
	"Put":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:putItem","ResultPath":"$.put",
		"Parameters":{"TableName":"users","Item":{"pk":{"S":"u1"},"n":{"N":"1"},"name":{"S":"ada"}}},"Next":"Update"},
	"Update":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:updateItem","ResultPath":"$.upd",
		"Parameters":{"TableName":"users","Key":{"pk":{"S":"u1"}},"UpdateExpression":"SET n = n + :one",
			"ExpressionAttributeValues":{":one":{"N":"4"}},"ReturnValues":"ALL_NEW"},"Next":"Get"},
	"Get":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:getItem","ResultPath":"$.got",
		"Parameters":{"TableName":"users","Key":{"pk":{"S":"u1"}}},"Next":"Dup"},
	"Dup":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:putItem","ResultPath":"$.dup",
		"Parameters":{"TableName":"users","Item":{"pk":{"S":"u1"}},"ConditionExpression":"attribute_not_exists(pk)"},
		"Catch":[{"ErrorEquals":["DynamoDB.ConditionalCheckFailedException"],"Next":"Del","ResultPath":"$.dupErr"}],"Next":"Del"},
	"Del":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:deleteItem","ResultPath":"$.del",
		"Parameters":{"TableName":"users","Key":{"pk":{"S":"u1"}},"ReturnValues":"ALL_OLD"},"End":true}}}`

	exec := runExpress(t, p, "ddb", def, `{}`)
	requireOK(t, exec)

	out := outputMap(t, exec)
	item := out["got"].(map[string]any)["Item"].(map[string]any)

	if item["n"].(map[string]any)["N"] != "5" || item["name"].(map[string]any)["S"] != "ada" {
		t.Fatalf("getItem Item = %v, want n=5 name=ada", item)
	}

	if upd := out["upd"].(map[string]any)["Attributes"].(map[string]any); upd["n"].(map[string]any)["N"] != "5" {
		t.Fatalf("updateItem ALL_NEW = %v", upd)
	}

	if e, _ := out["dupErr"].(map[string]any); e["Error"] != "DynamoDB.ConditionalCheckFailedException" {
		t.Fatalf("conditional put error = %v", out["dupErr"])
	}

	if _, ok := out["del"].(map[string]any)["Attributes"]; !ok {
		t.Fatalf("deleteItem ALL_OLD = %v", out["del"])
	}

	if got, err := p.DynamoDB.GetItem(context.Background(), "users", map[string]any{"pk": "u1"}); err == nil && got != nil {
		t.Fatalf("item still present after deleteItem: %v", got)
	}

	if len(out["put"].(map[string]any)) != 0 {
		t.Fatalf("putItem result = %v, want {}", out["put"])
	}
}

func TestTaskDynamoDBMissingTable(t *testing.T) {
	p := newAWS(t)

	def := `{"StartAt":"G","States":{"G":{"Type":"Task","Resource":"arn:aws:states:::dynamodb:getItem",
		"Parameters":{"TableName":"ghost","Key":{"pk":{"S":"a"}}},"End":true}}}`

	if exec := runExpress(t, p, "ddb-missing", def, `{}`); exec.Error != "DynamoDB.ResourceNotFoundException" {
		t.Fatalf("error = %q, want DynamoDB.ResourceNotFoundException", exec.Error)
	}
}

func TestTaskUnsupportedIntegrationFails(t *testing.T) {
	p := newAWS(t)

	def := `{"StartAt":"E","States":{"E":{"Type":"Task","Resource":"arn:aws:states:::ecs:runTask","End":true}}}`
	if exec := runExpress(t, p, "ecs", def, `{}`); exec.Status != driver.ExecStatusFailed || exec.Error != "States.Runtime" {
		t.Fatalf("execution = %s/%s, want FAILED States.Runtime", exec.Status, exec.Error)
	}
}

const childDef = `{"StartAt":"C","States":{"C":{"Type":"Pass","Result":{"answer":42},"End":true}}}`

func childMachine(t *testing.T, p *awsprov.Provider, def string) string {
	t.Helper()

	return createMachine(t, p, "child", driver.TypeStandard, def)
}

func TestTaskStartExecutionPatterns(t *testing.T) {
	p := newAWS(t)
	child := childMachine(t, p, childDef)

	cases := []struct {
		name, suffix string
		check        func(t *testing.T, out map[string]any)
	}{
		{"request-response", "", func(t *testing.T, out map[string]any) {
			if out["ExecutionArn"] == nil || out["StartDate"] == nil || out["Status"] != nil {
				t.Fatalf("output = %v, want just ExecutionArn and StartDate", out)
			}
		}},
		{".sync", ".sync", func(t *testing.T, out map[string]any) {
			if out["Status"] != "SUCCEEDED" || out["Output"] != `{"answer":42}` {
				t.Fatalf("output = %v, want Output as an escaped JSON string", out)
			}
		}},
		{".sync:2", ".sync:2", func(t *testing.T, out map[string]any) {
			if o, _ := out["Output"].(map[string]any); out["Status"] != "SUCCEEDED" || o["answer"] != float64(42) {
				t.Fatalf("output = %v, want Output as parsed JSON", out)
			}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := `{"StartAt":"Run","States":{"Run":{"Type":"Task","Resource":"arn:aws:states:::states:startExecution` + tc.suffix + `",
				"Parameters":{"StateMachineArn":"` + child + `","Input":{"k":"v"}},"End":true}}}`

			arn := startStandard(t, p, "parent"+tc.suffix, def, `{}`)
			exec := awaitExec(t, p, arn, driver.ExecStatusSucceeded)
			tc.check(t, outputMap(t, exec))
		})
	}
}

func TestTaskStartExecutionSyncChildFailure(t *testing.T) {
	p := newAWS(t)
	child := childMachine(t, p, failDefinition)

	def := `{"StartAt":"Run","States":{"Run":{"Type":"Task","Resource":"arn:aws:states:::states:startExecution.sync:2",
		"Parameters":{"StateMachineArn":"` + child + `"},
		"Catch":[{"ErrorEquals":["States.TaskFailed"],"Next":"Done","ResultPath":"$.err"}],"End":true},"Done":{"Type":"Succeed"}}}`

	exec := awaitExec(t, p, startStandard(t, p, "parent-fail", def, `{}`), driver.ExecStatusSucceeded)

	e, _ := outputMap(t, exec)["err"].(map[string]any)
	if e["Error"] != "States.TaskFailed" || !strings.Contains(e["Cause"].(string), `"Status":"FAILED"`) {
		t.Fatalf("caught = %v, want States.TaskFailed carrying the child's FAILED description", e)
	}
}

func TestTaskStartExecutionMissingMachine(t *testing.T) {
	p := newAWS(t)

	def := `{"StartAt":"Run","States":{"Run":{"Type":"Task","Resource":"arn:aws:states:::states:startExecution",
		"Parameters":{"StateMachineArn":"arn:aws:states:us-east-1:000000000000:stateMachine:ghost"},"End":true}}}`

	if exec := runExpress(t, p, "parent-missing", def, `{}`); exec.Error != "StepFunctions.StateMachineDoesNotExistException" {
		t.Fatalf("error = %q", exec.Error)
	}
}

const tokenQueueDef = `{"StartAt":"Wait","States":{"Wait":{"Type":"Task",
	"Resource":"arn:aws:states:::sqs:sendMessage.waitForTaskToken","TIMEOUT",
	"Parameters":{"QueueUrl":"URL","MessageBody":{"token.$":"$$.Task.Token","in.$":"$.v"}},
	"ResultPath":"$.answer","End":true}}}`

func tokenDef(url, timeout string) string {
	return strings.NewReplacer("URL", url, `"TIMEOUT",`, timeout).Replace(tokenQueueDef)
}

// tokenFromQueue reads the callback token the Task put in the queue.
func tokenFromQueue(t *testing.T, p *awsprov.Provider, url string) string {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if msgs := receiveAll(t, p, url); len(msgs) > 0 {
			var body struct {
				Token string `json:"token"`
				In    int    `json:"in"`
			}

			if err := json.Unmarshal([]byte(msgs[0].Body), &body); err != nil || body.Token == "" || body.In != 7 {
				t.Fatalf("callback message = %q (%v)", msgs[0].Body, err)
			}

			return body.Token
		}
	}

	t.Fatal("the Task never sent its callback message")

	return ""
}

func TestTaskWaitForTaskTokenSuccess(t *testing.T) {
	p := newAWS(t)
	q := newQueue(t, p, "cb")
	arn := startStandard(t, p, "cb-ok", tokenDef(q.URL, ""), `{"v":7}`)

	if got, _ := p.SFN.DescribeExecution(context.Background(), arn); got.Status != driver.ExecStatusRunning || !got.StopDate.IsZero() {
		t.Fatalf("parked execution = %+v, want RUNNING without a stop date", got)
	}

	token := tokenFromQueue(t, p, q.URL)

	if err := p.SFN.SendTaskSuccess(context.Background(), token, `{"approved":true}`); err != nil {
		t.Fatalf("SendTaskSuccess: %v", err)
	}

	exec := awaitExec(t, p, arn, driver.ExecStatusSucceeded)
	if !jsonEqual(t, exec.Output, `{"v":7,"answer":{"approved":true}}`) {
		t.Fatalf("output = %s", exec.Output)
	}

	// The token is closed: a second answer is TaskTimedOut, not success.
	err := p.SFN.SendTaskSuccess(context.Background(), token, `{}`)
	if !isException(err, driver.ExTaskTimedOut) {
		t.Fatalf("second SendTaskSuccess = %v, want TaskTimedOut", err)
	}

	hist, _ := p.SFN.GetExecutionHistory(context.Background(), arn, false)
	types := map[string]bool{}

	for i := range hist {
		types[hist[i].Type] = true
	}

	for _, want := range []string{"TaskScheduled", "TaskStarted", "TaskSubmitted", "TaskSucceeded"} {
		if !types[want] {
			t.Fatalf("history lacks %s: %v", want, types)
		}
	}
}

func isException(err error, name string) bool {
	var api *cerrors.Error

	return err != nil && stderrors.As(err, &api) && api.Reason == name
}

func TestTaskWaitForTaskTokenFailureAndCatch(t *testing.T) {
	p := newAWS(t)
	q := newQueue(t, p, "cb-fail")

	def := strings.Replace(tokenDef(q.URL, ""), `"End":true}}}`,
		`"Catch":[{"ErrorEquals":["Rejected"],"Next":"Ok","ResultPath":"$.err"}],"End":true},"Ok":{"Type":"Succeed"}}}`, 1)
	arn := startStandard(t, p, "cb-fail", def, `{"v":7}`)
	token := tokenFromQueue(t, p, q.URL)

	if err := p.SFN.SendTaskFailure(context.Background(), token, "Rejected", "no thanks"); err != nil {
		t.Fatalf("SendTaskFailure: %v", err)
	}

	exec := awaitExec(t, p, arn, driver.ExecStatusSucceeded)

	if e, _ := outputMap(t, exec)["err"].(map[string]any); e["Error"] != "Rejected" || e["Cause"] != "no thanks" {
		t.Fatalf("caught = %v", e)
	}
}

func TestTaskWaitForTaskTokenTimeout(t *testing.T) {
	p := newAWS(t)
	q := newQueue(t, p, "cb-timeout")

	arn := startStandard(t, p, "cb-timeout", tokenDef(q.URL, `"TimeoutSeconds":1,`), `{"v":7}`)
	token := tokenFromQueue(t, p, q.URL)

	exec := awaitExec(t, p, arn, driver.ExecStatusFailed)
	if exec.Error != "States.Timeout" {
		t.Fatalf("error = %q, want States.Timeout", exec.Error)
	}

	if err := p.SFN.SendTaskSuccess(context.Background(), token, `{}`); !isException(err, driver.ExTaskTimedOut) {
		t.Fatalf("late SendTaskSuccess = %v, want TaskTimedOut", err)
	}
}

func TestTaskHeartbeatKeepsTaskAliveThenTimesOut(t *testing.T) {
	p := newAWS(t)
	q := newQueue(t, p, "cb-hb")

	arn := startStandard(t, p, "cb-hb", tokenDef(q.URL, `"HeartbeatSeconds":1,`), `{"v":7}`)
	token := tokenFromQueue(t, p, q.URL)

	// Three beats 600ms apart outlive a 1s heartbeat window several times over.
	for i := 0; i < 3; i++ {
		time.Sleep(600 * time.Millisecond)

		if err := p.SFN.SendTaskHeartbeat(context.Background(), token); err != nil {
			t.Fatalf("SendTaskHeartbeat: %v", err)
		}
	}

	if got, _ := p.SFN.DescribeExecution(context.Background(), arn); got.Status != driver.ExecStatusRunning {
		t.Fatalf("status after heartbeats = %s, want RUNNING", got.Status)
	}

	// Heartbeats stop: the task times out.
	if exec := awaitExec(t, p, arn, driver.ExecStatusFailed); exec.Error != "States.Timeout" {
		t.Fatalf("error = %q, want States.Timeout", exec.Error)
	}
}

func TestSendTaskTokenErrors(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	if err := p.SFN.SendTaskSuccess(ctx, "bogus", `{}`); !isException(err, driver.ExInvalidToken) {
		t.Fatalf("malformed token = %v, want InvalidToken", err)
	}

	if err := p.SFN.SendTaskHeartbeat(ctx, "AQCEAAAAKgAAAAMAAAAAAAAAAeunknown"); !isException(err, driver.ExTaskDoesNotExist) {
		t.Fatalf("unknown well-formed token = %v, want TaskDoesNotExist", err)
	}

	q := newQueue(t, p, "cb-err")
	startStandard(t, p, "cb-err", tokenDef(q.URL, ""), `{"v":7}`)
	token := tokenFromQueue(t, p, q.URL)

	if err := p.SFN.SendTaskSuccess(ctx, token, `not json`); !isException(err, driver.ExInvalidOutput) {
		t.Fatalf("invalid output = %v, want InvalidOutput", err)
	}
}

func TestActivityTaskDispatch(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, err := p.SFN.CreateActivity(ctx, "worker", nil)
	if err != nil {
		t.Fatalf("CreateActivity: %v", err)
	}

	def := `{"StartAt":"Work","States":{"Work":{"Type":"Task","Resource":"` + actArn + `","End":true}}}`
	arn := startStandard(t, p, "act", def, `{"job":1}`)

	token, input, err := p.SFN.GetActivityTask(ctx, actArn, "w1")
	if err != nil || token == "" || input != `{"job":1}` {
		t.Fatalf("GetActivityTask = %q %q %v, want the scheduled input", token, input, err)
	}

	// The task was taken: another poll finds nothing.
	pollCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()

	if tok2, _, _ := p.SFN.GetActivityTask(pollCtx, actArn, "w2"); tok2 != "" {
		t.Fatalf("second worker got token %q for an already taken task", tok2)
	}

	if err = p.SFN.SendTaskSuccess(ctx, token, `{"done":1}`); err != nil {
		t.Fatalf("SendTaskSuccess: %v", err)
	}

	exec := awaitExec(t, p, arn, driver.ExecStatusSucceeded)
	if !jsonEqual(t, exec.Output, `{"done":1}`) {
		t.Fatalf("output = %s", exec.Output)
	}
}

func TestActivityTaskFailureAndTimeout(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "worker2", nil)

	failing := `{"StartAt":"Work","States":{"Work":{"Type":"Task","Resource":"` + actArn + `","End":true}}}`
	arn := startStandard(t, p, "act-fail", failing, `{}`)
	token, _, _ := p.SFN.GetActivityTask(ctx, actArn, "w")

	if err := p.SFN.SendTaskFailure(ctx, token, "Bad", "worker blew up"); err != nil {
		t.Fatalf("SendTaskFailure: %v", err)
	}

	if exec := awaitExec(t, p, arn, driver.ExecStatusFailed); exec.Error != "Bad" || exec.Cause != "worker blew up" {
		t.Fatalf("execution = %s/%s", exec.Error, exec.Cause)
	}

	timed := `{"StartAt":"Work","States":{"Work":{"Type":"Task","TimeoutSeconds":1,"Resource":"` + actArn + `","End":true}}}`
	arn2 := startStandard(t, p, "act-timeout", timed, `{}`)

	tok, _, _ := p.SFN.GetActivityTask(ctx, actArn, "w")
	if exec := awaitExec(t, p, arn2, driver.ExecStatusFailed); exec.Error != "States.Timeout" {
		t.Fatalf("error = %q, want States.Timeout", exec.Error)
	}

	if err := p.SFN.SendTaskHeartbeat(ctx, tok); !isException(err, driver.ExTaskTimedOut) {
		t.Fatalf("heartbeat after timeout = %v, want TaskTimedOut", err)
	}
}

func TestStopExecutionAbortsParkedRun(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "worker3", nil)
	def := `{"StartAt":"Work","States":{"Work":{"Type":"Task","Resource":"` + actArn + `","End":true}}}`
	arn := startStandard(t, p, "act-stop", def, `{}`)

	if _, err := p.SFN.StopExecution(ctx, arn, "Halt", "stopped by test"); err != nil {
		t.Fatalf("StopExecution: %v", err)
	}

	got, _ := p.SFN.DescribeExecution(ctx, arn)
	if got.Status != driver.ExecStatusAborted || got.Error != "Halt" || got.StopDate.IsZero() {
		t.Fatalf("stopped execution = %+v", got)
	}

	// The parked interpreter was canceled and must not overwrite ABORTED.
	time.Sleep(100 * time.Millisecond)

	if again, _ := p.SFN.DescribeExecution(ctx, arn); again.Status != driver.ExecStatusAborted || again.Output != "" {
		t.Fatalf("after cancel = %+v, want still ABORTED", again)
	}
}

func TestExpressRejectsCallbackTasks(t *testing.T) {
	p := newAWS(t)
	q := newQueue(t, p, "cb-express")

	exec := runExpress(t, p, "cb-express", tokenDef(q.URL, ""), `{"v":7}`)
	if exec.Status != driver.ExecStatusFailed || exec.Error != "States.Runtime" {
		t.Fatalf("execution = %s/%s, want FAILED States.Runtime", exec.Status, exec.Error)
	}
}

func TestSnapshotRestoreAbortsParkedRun(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()

	actArn, _, _ := p.SFN.CreateActivity(ctx, "worker4", nil)
	def := `{"StartAt":"Work","States":{"Work":{"Type":"Task","Resource":"` + actArn + `","End":true}}}`
	arn := startStandard(t, p, "act-snap", def, `{}`)

	snap, err := snapshottest.Take(ctx, p.SFN, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	p2 := newAWS(t)
	if err = p2.SFN.Restore(ctx, snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := p2.SFN.DescribeExecution(ctx, arn)
	if err != nil || got.Status != driver.ExecStatusAborted || got.Error != "CloudEmu.ExecutionInterrupted" {
		t.Fatalf("restored in-flight execution = %+v (%v), want ABORTED/CloudEmu.ExecutionInterrupted", got, err)
	}
}

func TestTaskSNSPublishBinaryAttributeRawDelivery(t *testing.T) {
	p := newAWS(t)
	ctx := context.Background()
	q := newQueue(t, p, "raw")

	topic, err := p.SNS.CreateTopic(ctx, notifdriver.TopicConfig{Name: "rawtopic"})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	if _, err = p.SNS.Subscribe(ctx, notifdriver.SubscriptionConfig{
		TopicID: topic.Name, Protocol: "sqs", Endpoint: q.ARN,
		Attributes: map[string]string{"RawMessageDelivery": "true"},
	}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	raw := []byte{0x00, 0xff, 0x10, 0x7f}
	def := `{"StartAt":"Pub","States":{"Pub":{"Type":"Task","Resource":"arn:aws:states:::sns:publish",
		"Parameters":{"TopicArn":"arn:aws:sns:us-east-1:000000000000:rawtopic","Message":"m","MessageAttributes":{
		"bin":{"DataType":"Binary","BinaryValue":"` + base64.StdEncoding.EncodeToString(raw) + `"},
		"str":{"DataType":"String","StringValue":"hello"}}},"End":true}}}`

	requireOK(t, runExpress(t, p, "sns-binary", def, `{}`))

	msgs := receiveAll(t, p, q.URL)
	if len(msgs) != 1 {
		t.Fatalf("queue holds %d messages, want 1", len(msgs))
	}

	attrs := msgs[0].MessageAttributes
	if string(attrs["bin"].BinaryValue) != string(raw) || attrs["bin"].DataType != "Binary" || attrs["bin"].StringValue != "" {
		t.Fatalf("binary attribute = %+v, want the original bytes", attrs["bin"])
	}

	if attrs["str"].StringValue != "hello" || attrs["str"].DataType != "String" {
		t.Fatalf("string attribute = %+v", attrs["str"])
	}
}
