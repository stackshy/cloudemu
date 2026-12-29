package sqs_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// queryNS opens an SQS query reply or error in its XML namespace.
const queryNS = ` xmlns="http://queue.amazonaws.com/doc/2012-11-05/">`

var errQuery = errors.New("unexpected query answer")

// queryClient sends SQS query-protocol requests (form POSTs signed with the
// aws-sdk-go-v2 SigV4 signer for sqs) to a server that serves every AWS
// service, as `cloudemu serve` does.
type queryClient struct {
	t   *testing.T
	url string
}

func newQueryClient(t *testing.T) *queryClient {
	t.Helper()

	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	t.Cleanup(ts.Close)

	return &queryClient{t: t, url: ts.URL}
}

// queryReply is one answer, read whole.
type queryReply struct {
	status int
	body   []byte
}

// call sends action with Version 2012-11-05 and the key/value pairs kv.
func (c *queryClient) call(action string, kv ...string) (*queryReply, error) {
	form := url.Values{"Action": {action}, "Version": {"2012-11-05"}}
	for i := 0; i+1 < len(kv); i += 2 {
		form.Set(kv[i], kv[i+1])
	}

	body := form.Encode()
	ctx := c.t.Context()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/", strings.NewReader(body))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")

	sum := sha256.Sum256([]byte(body))
	creds := aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}

	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(sum[:]), "sqs", "us-east-1", time.Now()); err != nil {
		return nil, err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)

	return &queryReply{status: resp.StatusCode, body: b}, err
}

// ok sends action and checks a 200 <action>Response in the SQS namespace.
func (c *queryClient) ok(action string, kv ...string) (*queryReply, error) {
	r, err := c.call(action, kv...)
	if err != nil {
		return nil, err
	}

	if r.status != http.StatusOK || !bytes.Contains(r.body, []byte("<"+action+"Response"+queryNS)) {
		return nil, fmt.Errorf("%w: %s: status %d: %s", errQuery, action, r.status, r.body)
	}

	return r, nil
}

// fails sends action and checks a 400 Sender error with code in the SQS
// ErrorResponse envelope.
func (c *queryClient) fails(code, action string, kv ...string) error {
	r, err := c.call(action, kv...)
	if err != nil {
		return err
	}

	if r.status != http.StatusBadRequest || !bytes.Contains(r.body, []byte("<ErrorResponse"+queryNS)) {
		return fmt.Errorf("%w: %s: status %d: %s", errQuery, action, r.status, r.body)
	}

	if err := r.want("Type", "Sender"); err != nil {
		return err
	}

	return r.want("Code", code)
}

// texts returns the text of every leaf element named name, in order.
func (r *queryReply) texts(name string) []string {
	var out []string

	dec := xml.NewDecoder(bytes.NewReader(r.body))

	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}

		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == name {
			var s string
			if dec.DecodeElement(&s, &se) == nil {
				out = append(out, s)
			}
		}
	}
}

// text is the text of the only element named name, or "".
func (r *queryReply) text(name string) string { return strings.Join(r.texts(name), "") }

// want checks the texts of every element named name.
func (r *queryReply) want(name string, want ...string) error {
	if got := r.texts(name); !slices.Equal(got, want) {
		return fmt.Errorf("%w: %s %q, want %q: %s", errQuery, name, got, want, r.body)
	}

	return nil
}

// TestQueryProtocol drives every SQS operation over the query protocol: form
// parameters in, XML replies and ErrorResponse errors out, against the same
// queues the JSON protocol serves.
func TestQueryProtocol(t *testing.T) {
	cases := []struct {
		name string
		run  func(c *queryClient) error
	}{
		{"queues", queryQueues},
		{"messages", queryMessages},
		{"batches", queryBatches},
		{"permissions and move tasks", queryPermissionsAndMoves},
		{"errors", queryErrors},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(newQueryClient(t)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// queryQueues covers the queue lifecycle, attributes, tags and the
// dead-letter source list.
func queryQueues(c *queryClient) error {
	r, err := c.ok("CreateQueue", "QueueName", "wire-dlq")
	if err != nil {
		return err
	}

	dlqURL := r.text("QueueUrl")

	if r, err = c.ok("GetQueueAttributes", "QueueUrl", dlqURL, "AttributeName.1", "QueueArn"); err != nil {
		return err
	}

	dlqARN := r.text("Value")
	redrive := `{"deadLetterTargetArn":"` + dlqARN + `","maxReceiveCount":"3"}`

	if r, err = c.ok("CreateQueue", "QueueName", "wire-q", "Attribute.1.Name", "VisibilityTimeout", "Attribute.1.Value", "30",
		"Attribute.2.Name", "RedrivePolicy", "Attribute.2.Value", redrive, "Tag.1.Key", "team", "Tag.1.Value", "core"); err != nil {
		return err
	}

	qURL := r.text("QueueUrl")

	steps := []struct {
		action string
		kv     []string
		name   string
		want   []string
	}{
		{"GetQueueUrl", []string{"QueueName", "wire-q"}, "QueueUrl", []string{qURL}},
		{"ListQueues", []string{"QueueNamePrefix", "wire-"}, "QueueUrl", []string{dlqURL, qURL}},
		{"SetQueueAttributes", []string{"QueueUrl", qURL, "Attribute.1.Name", "MessageRetentionPeriod", "Attribute.1.Value", "3600"}, "Value", nil},
		{"GetQueueAttributes", []string{"QueueUrl", qURL, "AttributeName.1", "MessageRetentionPeriod"}, "Value", []string{"3600"}},
		{"GetQueueAttributes", []string{"QueueUrl", qURL, "AttributeName.1", "VisibilityTimeout"}, "Name", []string{"VisibilityTimeout"}},
		{"TagQueue", []string{"QueueUrl", qURL, "Tag.1.Key", "env", "Tag.1.Value", "dev"}, "Key", nil},
		{"ListQueueTags", []string{"QueueUrl", qURL}, "Key", []string{"env", "team"}},
		{"UntagQueue", []string{"QueueUrl", qURL, "TagKey.1", "env"}, "Key", nil},
		{"ListQueueTags", []string{"QueueUrl", qURL}, "Value", []string{"core"}},
		{"ListDeadLetterSourceQueues", []string{"QueueUrl", dlqURL}, "QueueUrl", []string{qURL}},
		{"PurgeQueue", []string{"QueueUrl", qURL}, "QueueUrl", nil},
		{"DeleteQueue", []string{"QueueUrl", qURL}, "QueueUrl", nil},
		{"DeleteQueue", []string{"QueueUrl", dlqURL}, "QueueUrl", nil},
	}

	for _, s := range steps {
		r, err := c.ok(s.action, s.kv...)
		if err != nil {
			return err
		}

		if err := r.want(s.name, s.want...); err != nil {
			return fmt.Errorf("%s: %w", s.action, err)
		}
	}

	return c.fails("AWS.SimpleQueueService.NonExistentQueue", "GetQueueUrl", "QueueName", "wire-q")
}

// queryMessages sends a message with string, number and binary attributes,
// receives it with its attributes, changes its visibility and deletes it.
func queryMessages(c *queryClient) error {
	r, err := c.ok("CreateQueue", "QueueName", "wire-msg")
	if err != nil {
		return err
	}

	q := r.text("QueueUrl")
	bin := base64.StdEncoding.EncodeToString([]byte{0, 1, 2})

	if r, err = c.ok("SendMessage", "QueueUrl", q, "MessageBody", "hello wire", "DelaySeconds", "0",
		"MessageAttribute.1.Name", "kind", "MessageAttribute.1.Value.DataType", "String", "MessageAttribute.1.Value.StringValue", "greeting",
		"MessageAttribute.2.Name", "blob", "MessageAttribute.2.Value.DataType", "Binary", "MessageAttribute.2.Value.BinaryValue", bin,
		"MessageAttribute.3.Name", "n", "MessageAttribute.3.Value.DataType", "Number", "MessageAttribute.3.Value.StringValue", "7"); err != nil {
		return err
	}

	if r.text("MessageId") == "" || len(r.text("MD5OfMessageAttributes")) != 32 {
		return fmt.Errorf("%w: SendMessage: %s", errQuery, r.body)
	}

	if r, err = c.ok("ReceiveMessage", "QueueUrl", q, "AttributeName.1", "All", "MessageAttributeName.1", "All",
		"MaxNumberOfMessages", "1"); err != nil {
		return err
	}

	for name, want := range map[string][]string{
		"Body": {"hello wire"}, "BinaryValue": {bin}, "StringValue": {"greeting", "7"}, "DataType": {"Binary", "String", "Number"},
	} {
		if err := r.want(name, want...); err != nil {
			return fmt.Errorf("ReceiveMessage: %w", err)
		}
	}

	if !slices.Contains(r.texts("Name"), "SentTimestamp") {
		return fmt.Errorf("%w: ReceiveMessage has no SentTimestamp attribute: %s", errQuery, r.body)
	}

	if _, err = c.ok("ChangeMessageVisibility", "QueueUrl", q, "ReceiptHandle", r.text("ReceiptHandle"), "VisibilityTimeout", "0"); err != nil {
		return err
	}

	if r, err = c.ok("ReceiveMessage", "QueueUrl", q); err != nil {
		return err
	}

	if _, err = c.ok("DeleteMessage", "QueueUrl", q, "ReceiptHandle", r.text("ReceiptHandle")); err != nil {
		return err
	}

	if r, err = c.ok("ReceiveMessage", "QueueUrl", q); err != nil {
		return err
	}

	return r.want("Message")
}

// queryBatches covers the three batch operations, with a failed entry.
func queryBatches(c *queryClient) error {
	r, err := c.ok("CreateQueue", "QueueName", "wire-batch")
	if err != nil {
		return err
	}

	q := r.text("QueueUrl")

	if r, err = c.ok("SendMessageBatch", "QueueUrl", q,
		"SendMessageBatchRequestEntry.1.Id", "a", "SendMessageBatchRequestEntry.1.MessageBody", "one",
		"SendMessageBatchRequestEntry.2.Id", "b", "SendMessageBatchRequestEntry.2.MessageBody", "two",
		"SendMessageBatchRequestEntry.2.DelaySeconds", "0",
		"SendMessageBatchRequestEntry.2.MessageAttribute.1.Name", "k",
		"SendMessageBatchRequestEntry.2.MessageAttribute.1.Value.DataType", "String",
		"SendMessageBatchRequestEntry.2.MessageAttribute.1.Value.StringValue", "v"); err != nil {
		return err
	}

	if err := r.want("Id", "a", "b"); err != nil {
		return fmt.Errorf("SendMessageBatch: %w", err)
	}

	if r, err = c.ok("ReceiveMessage", "QueueUrl", q, "MaxNumberOfMessages", "10"); err != nil {
		return err
	}

	handles := r.texts("ReceiptHandle")
	if len(handles) != 2 {
		return fmt.Errorf("%w: ReceiveMessage returned %d messages: %s", errQuery, len(handles), r.body)
	}

	if r, err = c.ok("ChangeMessageVisibilityBatch", "QueueUrl", q,
		"ChangeMessageVisibilityBatchRequestEntry.1.Id", "x", "ChangeMessageVisibilityBatchRequestEntry.1.ReceiptHandle", handles[0],
		"ChangeMessageVisibilityBatchRequestEntry.1.VisibilityTimeout", "60"); err != nil {
		return err
	}

	if err := r.want("Id", "x"); err != nil {
		return fmt.Errorf("ChangeMessageVisibilityBatch: %w", err)
	}

	if r, err = c.ok("DeleteMessageBatch", "QueueUrl", q,
		"DeleteMessageBatchRequestEntry.1.Id", "d1", "DeleteMessageBatchRequestEntry.1.ReceiptHandle", handles[0],
		"DeleteMessageBatchRequestEntry.2.Id", "d2", "DeleteMessageBatchRequestEntry.2.ReceiptHandle", handles[1]); err != nil {
		return err
	}

	if err := r.want("Id", "d1", "d2"); err != nil {
		return fmt.Errorf("DeleteMessageBatch: %w", err)
	}

	if r, err = c.ok("ChangeMessageVisibilityBatch", "QueueUrl", q,
		"ChangeMessageVisibilityBatchRequestEntry.1.Id", "bad", "ChangeMessageVisibilityBatchRequestEntry.1.ReceiptHandle", "not-a-handle",
		"ChangeMessageVisibilityBatchRequestEntry.1.VisibilityTimeout", "10"); err != nil {
		return err
	}

	for name, want := range map[string]string{"Id": "bad", "Code": "ReceiptHandleIsInvalid", "SenderFault": "true"} {
		if err := r.want(name, want); err != nil {
			return fmt.Errorf("ChangeMessageVisibilityBatch with a bad handle: %w", err)
		}
	}

	if !strings.Contains(string(r.body), "<BatchResultErrorEntry><Code>") {
		return fmt.Errorf("%w: ChangeMessageVisibilityBatch with a bad handle: %s", errQuery, r.body)
	}

	if r, err = c.ok("DeleteMessageBatch", "QueueUrl", q,
		"DeleteMessageBatchRequestEntry.1.Id", "bad", "DeleteMessageBatchRequestEntry.1.ReceiptHandle", "not-a-handle"); err != nil {
		return err
	}

	for name, want := range map[string]string{"Id": "bad", "Code": "ReceiptHandleIsInvalid", "SenderFault": "true"} {
		if err := r.want(name, want); err != nil {
			return fmt.Errorf("DeleteMessageBatch with a bad handle: %w", err)
		}
	}

	if !strings.Contains(string(r.body), "<BatchResultErrorEntry><Code>") {
		return fmt.Errorf("%w: DeleteMessageBatch with a bad handle: %s", errQuery, r.body)
	}

	return nil
}

// queryPermissionsAndMoves covers AddPermission, RemovePermission and the
// message move tasks.
func queryPermissionsAndMoves(c *queryClient) error {
	r, err := c.ok("CreateQueue", "QueueName", "wire-perm-dlq")
	if err != nil {
		return err
	}

	dlq := r.text("QueueUrl")

	if r, err = c.ok("GetQueueAttributes", "QueueUrl", dlq, "AttributeName.1", "QueueArn"); err != nil {
		return err
	}

	dlqARN := r.text("Value")

	if _, err = c.ok("CreateQueue", "QueueName", "wire-perm", "Attribute.1.Name", "RedrivePolicy",
		"Attribute.1.Value", `{"deadLetterTargetArn":"`+dlqARN+`","maxReceiveCount":"1"}`); err != nil {
		return err
	}

	if _, err = c.ok("AddPermission", "QueueUrl", dlq, "Label", "p1", "AWSAccountId.1", "111122223333",
		"ActionName.1", "SendMessage", "ActionName.2", "ReceiveMessage"); err != nil {
		return err
	}

	if r, err = c.ok("GetQueueAttributes", "QueueUrl", dlq, "AttributeName.1", "Policy"); err != nil {
		return err
	}

	if !strings.Contains(r.text("Value"), `"Sid":"p1"`) {
		return fmt.Errorf("%w: Policy after AddPermission: %s", errQuery, r.body)
	}

	if _, err = c.ok("RemovePermission", "QueueUrl", dlq, "Label", "p1"); err != nil {
		return err
	}

	if r, err = c.ok("StartMessageMoveTask", "SourceArn", dlqARN, "MaxNumberOfMessagesPerSecond", "5"); err != nil {
		return err
	}

	if r.text("TaskHandle") == "" {
		return fmt.Errorf("%w: StartMessageMoveTask: %s", errQuery, r.body)
	}

	if r, err = c.ok("ListMessageMoveTasks", "SourceArn", dlqARN); err != nil {
		return err
	}

	if err := r.want("SourceArn", dlqARN); err != nil {
		return fmt.Errorf("ListMessageMoveTasks: %w", err)
	}

	return c.fails("ResourceNotFoundException", "CancelMessageMoveTask", "TaskHandle", "bm8tc3VjaC10YXNr")
}

// queryErrors covers an unknown action, a missing queue and a parameter that
// is not a number.
func queryErrors(c *queryClient) error {
	if err := c.fails("InvalidAction", "FrobnicateThings"); err != nil {
		return err
	}

	if err := c.fails("AWS.SimpleQueueService.NonExistentQueue", "SendMessage",
		"QueueUrl", c.url+"/000000000000/no-such-queue", "MessageBody", "x"); err != nil {
		return err
	}

	r, err := c.ok("CreateQueue", "QueueName", "wire-err")
	if err != nil {
		return err
	}

	return c.fails("InvalidParameterValue", "ReceiveMessage", "QueueUrl", r.text("QueueUrl"), "MaxNumberOfMessages", "ten")
}
