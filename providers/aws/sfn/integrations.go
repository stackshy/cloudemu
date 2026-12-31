package sfn

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/aws/sfn/asl"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// QueueSender is the Task->SQS seam (sqs:sendMessage). The SQS mock satisfies it.
type QueueSender interface {
	SendMessage(ctx context.Context, input mqdriver.SendMessageInput) (*mqdriver.SendMessageOutput, error)
}

// TopicPublisher is the Task->SNS seam (sns:publish). The SNS mock satisfies it.
type TopicPublisher interface {
	Publish(ctx context.Context, input notifdriver.PublishInput) (*notifdriver.PublishOutput, error)
}

// ItemStore is the Task->DynamoDB seam (dynamodb:getItem/putItem/updateItem/
// deleteItem). The DynamoDB mock satisfies it; the conditional writers evaluate
// ConditionExpression atomically, exactly as the DynamoDB wire handler uses them.
type ItemStore interface {
	DescribeTable(ctx context.Context, name string) (*dbdriver.TableConfig, error)
	GetItem(ctx context.Context, table string, key map[string]any) (map[string]any, error)
	PutItemConditional(ctx context.Context, table string, item map[string]any, cond dbdriver.Condition) (map[string]any, error)
	DeleteItemConditional(ctx context.Context, table string, key map[string]any, cond dbdriver.Condition) (map[string]any, error)
	UpdateItemConditional(
		ctx context.Context, input dbdriver.UpdateItemInput, cond dbdriver.Condition,
	) (updated, old map[string]any, err error)
}

// SetQueueSender wires the SQS backend for sqs:sendMessage Tasks.
func (m *Mock) SetQueueSender(q QueueSender) { m.queues = q }

// SetTopicPublisher wires the SNS backend for sns:publish Tasks.
func (m *Mock) SetTopicPublisher(t TopicPublisher) { m.topics = t }

// SetItemStore wires the DynamoDB backend for dynamodb:* Tasks.
func (m *Mock) SetItemStore(i ItemStore) { m.items = i }

// Service names and ASL exception prefixes. The optimized integrations prefix
// errors SQS/SNS/DynamoDB; the aws-sdk forms use Sqs/Sns/DynamoDb.
const (
	svcSQS      = "sqs"
	svcSNS      = "sns"
	svcDynamoDB = "dynamodb"
	svcStates   = "states"
	statusBad   = 400

	// errStatesRuntime is the ASL error for an integration that cannot run.
	errStatesRuntime = "States.Runtime"
	attrMessageID    = "MessageId"
	attrAttributes   = "Attributes"
	returnAllOld     = "ALL_OLD"
	evAborted        = "ExecutionAborted"
)

// Integrations returns the interpreter seam backed by this mock.
func (m *Mock) integrations() asl.Integrations { return &integrations{m: m} }

type integrations struct{ m *Mock }

// taskCall returns the ctx of one call a task makes into a service, and the
// function that ends the call and runs its side effects. Without it the
// effects would wait for the end of the execution, or run under a lock of the
// called service in a background run.
func taskCall(ctx context.Context) (scoped context.Context, done func()) {
	return lifecycle.Boundary(lifecycle.WithoutBoundary(ctx))
}

func (i *integrations) NewCallback(spec asl.CallbackSpec) asl.PendingTask {
	return i.m.newPending(spec)
}

// CallService runs one request-response integration call.
func (i *integrations) CallService(ctx context.Context, c asl.ServiceCall) (any, *asl.CallError) {
	ctx, done := taskCall(ctx)
	defer done()

	switch c.Service {
	case svcSQS:
		return i.m.sqsCall(ctx, &c)
	case svcSNS:
		return i.m.snsCall(ctx, &c)
	case svcDynamoDB:
		return i.m.dynamoCall(ctx, &c)
	default:
		return nil, &asl.CallError{Code: errStatesRuntime, Cause: fmt.Sprintf("unsupported integration %s:%s", c.Service, c.Action)}
	}
}

// StartExecution starts a child execution (states:startExecution), bounding
// nesting by the shared recursion guard.
func (i *integrations) StartExecution(ctx context.Context, arn, name, input string) (asl.ChildRun, *asl.CallError) {
	depth := recursionguard.Depth(ctx)
	if depth >= recursionguard.MaxDepth {
		return asl.ChildRun{}, &asl.CallError{Code: errStatesRuntime,
			Cause: "nested states:startExecution exceeded the maximum recursion depth"}
	}

	ctx, done := taskCall(ctx)
	defer done()

	exec, err := i.m.StartExecution(recursionguard.WithDepth(ctx, depth+1),
		driver.StartExecutionInput{StateMachineArn: arn, Name: name, Input: input})
	if err != nil {
		return asl.ChildRun{}, sfnCallError(err)
	}

	return asl.ChildRun{ExecutionArn: exec.ARN, StartDate: exec.StartDate}, nil
}

// StopExecution aborts a child execution on behalf of a parent that was stopped
// or timed out while waiting on it (.sync).
func (i *integrations) StopExecution(ctx context.Context, arn, errCode, cause string) {
	ctx, done := taskCall(ctx)
	defer done()

	_, _ = i.m.StopExecution(ctx, arn, errCode, cause)
}

// AwaitExecution blocks until the child execution closes, reading its stored
// (final) record, not the AsyncSettle-observed one.
func (i *integrations) AwaitExecution(ctx context.Context, arn string) (asl.ChildOutcome, error) {
	ed, err := i.m.getExec(arn)
	if err != nil {
		return asl.ChildOutcome{}, err
	}

	if run := i.m.runs.get(ed.gen); run != nil {
		if waitErr := awaitRun(ctx, run); waitErr != nil {
			return asl.ChildOutcome{}, waitErr
		}
	}

	// Read again: the run may have closed the execution meanwhile.
	if ed, err = i.m.getExec(arn); err != nil {
		return asl.ChildOutcome{}, err
	}

	e := &ed.exec

	return asl.ChildOutcome{
		ExecutionArn: e.ARN, StateMachineArn: e.StateMachineArn, Name: e.Name, Status: e.Status,
		Input: e.Input, Output: e.Output, Error: e.Error, Cause: e.Cause, StartDate: e.StartDate, StopDate: e.StopDate,
	}, nil
}

// awaitRun waits until run ended, with the write scope of ctx parked.
func awaitRun(ctx context.Context, run *runHandle) error {
	resume := snapshot.Park(ctx)
	defer resume()

	select {
	case <-run.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// sfnCallError maps a Step Functions API error to the StepFunctions.<Name>Exception
// error name an integration reports.
func sfnCallError(err error) *asl.CallError {
	if ex := cerrors.ReasonOf(err); ex != "" {
		return &asl.CallError{Code: "StepFunctions." + exceptionName(ex), Cause: err.Error()}
	}

	return &asl.CallError{Code: "States.TaskFailed", Cause: err.Error()}
}

func exceptionName(ex string) string {
	if strings.HasSuffix(ex, "Exception") {
		return ex
	}

	return ex + "Exception"
}

// errPrefix is the exception-name prefix of a service for the integration style.
func errPrefix(c *asl.ServiceCall) string {
	switch c.Service {
	case svcSQS:
		return pickStr(c.SDK, "Sqs", "SQS")
	case svcSNS:
		return pickStr(c.SDK, "Sns", "SNS")
	default:
		return pickStr(c.SDK, "DynamoDb", "DynamoDB")
	}
}

func pickStr(cond bool, a, b string) string {
	if cond {
		return a
	}

	return b
}

// serviceError maps a driver error to the integration's <Prefix>.<Name>Exception
// code with an AWS-SDK-shaped cause.
func serviceError(c *asl.ServiceCall, err error) *asl.CallError {
	name := "ServiceException"

	switch {
	case cerrors.ReasonOf(err) == dbdriver.ReasonConditionalCheckFailed:
		name = "ConditionalCheckFailedException"
	case cerrors.IsNotFound(err):
		name = map[string]string{
			svcSQS: "QueueDoesNotExistException", svcSNS: "NotFoundException", svcDynamoDB: "ResourceNotFoundException",
		}[c.Service]
	case cerrors.IsInvalidArgument(err):
		name = map[string]string{
			svcSQS: "InvalidParameterValueException", svcSNS: "InvalidParameterException", svcDynamoDB: "ValidationException",
		}[c.Service]
	}

	svc := map[string]string{svcSQS: "Sqs", svcSNS: "Sns", svcDynamoDB: "DynamoDb"}[c.Service]

	return &asl.CallError{
		Code:  errPrefix(c) + "." + name,
		Cause: fmt.Sprintf("%s (Service: %s, Status Code: %d)", cerrors.Message(err), svc, statusBad),
	}
}

func strParam(p map[string]any, k string) string {
	switch v := p[k].(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

func missing(c *asl.ServiceCall, field string) *asl.CallError {
	return &asl.CallError{Code: errPrefix(c) + ".ValidationException",
		Cause: fmt.Sprintf("The required parameter '%s' is missing (Service: %s)", field, c.Service)}
}

func (m *Mock) sqsCall(ctx context.Context, c *asl.ServiceCall) (any, *asl.CallError) {
	if c.Action != "sendMessage" {
		return nil, unsupported(c)
	}

	if m.queues == nil {
		return nil, notWired(c)
	}

	url, body := strParam(c.Params, "QueueUrl"), strParam(c.Params, "MessageBody")
	if url == "" {
		return nil, missing(c, "QueueUrl")
	}

	if _, ok := c.Params["MessageBody"]; !ok {
		return nil, missing(c, "MessageBody")
	}

	in := mqdriver.SendMessageInput{
		QueueURL: url, Body: body,
		GroupID: strParam(c.Params, "MessageGroupId"), DeduplicationID: strParam(c.Params, "MessageDeduplicationId"),
	}

	if d, ok := c.Params["DelaySeconds"].(float64); ok {
		in.DelaySeconds, in.DelaySecondsSet = int(d), true
	}

	in.MessageAttributes = sqsAttributes(c.Params["MessageAttributes"])

	out, err := m.queues.SendMessage(ctx, in)
	if err != nil {
		return nil, serviceError(c, err)
	}

	res := map[string]any{"MD5OfMessageBody": mqdriver.MD5OfBody(body), attrMessageID: out.MessageID}
	if sum := mqdriver.MD5OfMessageAttributes(in.MessageAttributes); sum != "" {
		res["MD5OfMessageAttributes"] = sum
	}

	if out.SequenceNumber != "" {
		res["SequenceNumber"] = out.SequenceNumber
	}

	return res, nil
}

func sqsAttributes(v any) map[string]mqdriver.MessageAttributeValue {
	raw, ok := v.(map[string]any)
	if !ok {
		return nil
	}

	out := make(map[string]mqdriver.MessageAttributeValue, len(raw))

	for k, a := range raw {
		am, _ := a.(map[string]any)

		v := mqdriver.MessageAttributeValue{DataType: strParam(am, "DataType"), StringValue: strParam(am, "StringValue")}
		if b, err := base64.StdEncoding.DecodeString(strParam(am, "BinaryValue")); err == nil && len(b) > 0 {
			v.BinaryValue = b
		}

		out[k] = v
	}

	return out
}

func (m *Mock) snsCall(ctx context.Context, c *asl.ServiceCall) (any, *asl.CallError) {
	if c.Action != "publish" {
		return nil, unsupported(c)
	}

	if m.topics == nil {
		return nil, notWired(c)
	}

	arn := strParam(c.Params, "TopicArn")
	if arn == "" {
		return nil, missing(c, "TopicArn")
	}

	in := notifdriver.PublishInput{
		TopicID: arn[strings.LastIndex(arn, ":")+1:], Subject: strParam(c.Params, "Subject"),
		Message: strParam(c.Params, "Message"), MessageGroupID: strParam(c.Params, "MessageGroupId"),
		MessageDeduplicationID: strParam(c.Params, "MessageDeduplicationId"),
	}

	if attrs, ok := c.Params["MessageAttributes"].(map[string]any); ok {
		in.Attributes = make(map[string]string, len(attrs))
		in.AttributeEntries = make(map[string]notifdriver.MessageAttribute, len(attrs))

		for k, a := range attrs {
			am, _ := a.(map[string]any)
			val := strParam(am, "StringValue")
			in.Attributes[k] = val

			if val == "" {
				val = strParam(am, "BinaryValue")
			}

			in.AttributeEntries[k] = notifdriver.MessageAttribute{DataType: strParam(am, "DataType"), Value: val}
		}
	}

	out, err := m.topics.Publish(ctx, in)
	if err != nil {
		return nil, serviceError(c, err)
	}

	res := map[string]any{attrMessageID: out.MessageID}
	if out.SequenceNumber != "" {
		res["SequenceNumber"] = out.SequenceNumber
	}

	return res, nil
}

func unsupported(c *asl.ServiceCall) *asl.CallError {
	return &asl.CallError{Code: errStatesRuntime, Cause: fmt.Sprintf("unsupported integration %s:%s", c.Service, c.Action)}
}

func notWired(c *asl.ServiceCall) *asl.CallError {
	return &asl.CallError{Code: errStatesRuntime, Cause: fmt.Sprintf("the %s backend is not available", c.Service)}
}

func (m *Mock) dynamoCall(ctx context.Context, c *asl.ServiceCall) (any, *asl.CallError) {
	if m.items == nil {
		return nil, notWired(c)
	}

	table := strParam(c.Params, "TableName")
	if table == "" {
		return nil, missing(c, "TableName")
	}

	if _, err := m.items.DescribeTable(ctx, table); err != nil {
		return nil, serviceError(c, err)
	}

	cond := dynamoCondition(c.Params)
	returnValues := strings.ToUpper(strParam(c.Params, "ReturnValues"))

	switch c.Action {
	case "getItem":
		return m.dynamoGet(ctx, c, table)
	case "putItem":
		item, _ := c.Params["Item"].(map[string]any)

		old, err := m.items.PutItemConditional(ctx, table, dbdriver.UnmarshalItem(item), cond)

		return attributesResult(c, returnValues, old, err)
	case "deleteItem":
		key, _ := c.Params["Key"].(map[string]any)

		old, err := m.items.DeleteItemConditional(ctx, table, dbdriver.UnmarshalItem(key), cond)

		return attributesResult(c, returnValues, old, err)
	case "updateItem":
		return m.dynamoUpdate(ctx, c, table, cond, returnValues)
	default:
		return nil, unsupported(c)
	}
}

func dynamoCondition(p map[string]any) dbdriver.Condition {
	names := map[string]string{}

	if n, ok := p["ExpressionAttributeNames"].(map[string]any); ok {
		for k, v := range n {
			names[k], _ = v.(string)
		}
	}

	vals, _ := p["ExpressionAttributeValues"].(map[string]any)

	return dbdriver.Condition{
		Expression: strParam(p, "ConditionExpression"), Names: names, Values: dbdriver.UnmarshalItem(vals),
	}
}

func (m *Mock) dynamoGet(ctx context.Context, c *asl.ServiceCall, table string) (any, *asl.CallError) {
	key, _ := c.Params["Key"].(map[string]any)

	item, err := m.items.GetItem(ctx, table, dbdriver.UnmarshalItem(key))
	if err != nil {
		if cerrors.IsNotFound(err) {
			return map[string]any{}, nil
		}

		return nil, serviceError(c, err)
	}

	if item == nil {
		return map[string]any{}, nil
	}

	if pe := strParam(c.Params, "ProjectionExpression"); pe != "" {
		names := map[string]string{}

		if n, ok := c.Params["ExpressionAttributeNames"].(map[string]any); ok {
			for k, v := range n {
				names[k], _ = v.(string)
			}
		}

		paths, perr := expr.ParseProjection(pe, names)
		if perr != nil {
			return nil, serviceError(c, perr)
		}

		item = expr.Project(item, paths)
	}

	return map[string]any{"Item": dbdriver.MarshalItem(item)}, nil
}

func (m *Mock) dynamoUpdate(
	ctx context.Context, c *asl.ServiceCall, table string, cond dbdriver.Condition, returnValues string,
) (any, *asl.CallError) {
	key, _ := c.Params["Key"].(map[string]any)
	names := cond.Names

	updated, old, err := m.items.UpdateItemConditional(ctx, dbdriver.UpdateItemInput{
		Table: table, Key: dbdriver.UnmarshalItem(key), UpdateExpression: strParam(c.Params, "UpdateExpression"),
		ExprNames: names, ExprValues: cond.Values,
	}, cond)
	if err != nil {
		return nil, serviceError(c, err)
	}

	switch returnValues {
	case "ALL_NEW":
		return map[string]any{attrAttributes: dbdriver.MarshalItem(updated)}, nil
	case returnAllOld:
		return map[string]any{attrAttributes: dbdriver.MarshalItem(old)}, nil
	case "UPDATED_NEW":
		return map[string]any{attrAttributes: dbdriver.MarshalItem(changed(old, updated, false))}, nil
	case "UPDATED_OLD":
		return map[string]any{attrAttributes: dbdriver.MarshalItem(changed(old, updated, true))}, nil
	default:
		return map[string]any{}, nil
	}
}

// changed returns the attributes an update touched (their old or new values).
func changed(old, updated map[string]any, wantOld bool) map[string]any {
	out := map[string]any{}

	for k, nv := range updated {
		if ov, ok := old[k]; !ok || !reflect.DeepEqual(ov, nv) {
			if wantOld {
				if ok {
					out[k] = ov
				}
			} else {
				out[k] = nv
			}
		}
	}

	if wantOld {
		for k, ov := range old {
			if _, ok := updated[k]; !ok {
				out[k] = ov
			}
		}
	}

	return out
}

// attributesResult is the putItem/deleteItem result: {} unless ReturnValues is
// ALL_OLD, which echoes the prior item under Attributes.
func attributesResult(c *asl.ServiceCall, returnValues string, old map[string]any, err error) (any, *asl.CallError) {
	if err != nil {
		return nil, serviceError(c, err)
	}

	if returnValues == returnAllOld && old != nil {
		return map[string]any{attrAttributes: dbdriver.MarshalItem(old)}, nil
	}

	return map[string]any{}, nil
}
