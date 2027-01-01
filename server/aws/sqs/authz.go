package sqs

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// queueRef says where an operation names its queue.
type queueRef int

const (
	refQueueURL   queueRef = iota // QueueUrl
	refQueueName                  // QueueName (CreateQueue, GetQueueUrl)
	refSourceArn                  // SourceArn (message move tasks)
	refTaskHandle                 // TaskHandle, which carries the source ARN
	refNoResource                 // account-level, Resource "*"
)

// queueOps maps every operation ServeHTTP dispatches to where it names its
// queue, as listed under "Actions defined by Amazon SQS". The IAM action is
// the operation name, except that a batch operation has no action of its
// own: AWS authorizes SendMessageBatch as sqs:SendMessage, and so on.
//
//nolint:gochecknoglobals,goconst // static lookup table of the operation names the dispatch switch lists
var queueOps = map[string]queueRef{
	"CreateQueue":                  refQueueName,
	"GetQueueUrl":                  refQueueName,
	"ListQueues":                   refNoResource,
	"DeleteQueue":                  refQueueURL,
	"SendMessage":                  refQueueURL,
	"SendMessageBatch":             refQueueURL,
	"ReceiveMessage":               refQueueURL,
	"DeleteMessage":                refQueueURL,
	"DeleteMessageBatch":           refQueueURL,
	"ChangeMessageVisibility":      refQueueURL,
	"ChangeMessageVisibilityBatch": refQueueURL,
	"ListDeadLetterSourceQueues":   refQueueURL,
	"GetQueueAttributes":           refQueueURL,
	"SetQueueAttributes":           refQueueURL,
	"PurgeQueue":                   refQueueURL,
	"TagQueue":                     refQueueURL,
	"UntagQueue":                   refQueueURL,
	"ListQueueTags":                refQueueURL,
	"AddPermission":                refQueueURL,
	"RemovePermission":             refQueueURL,
	"StartMessageMoveTask":         refSourceArn,
	"CancelMessageMoveTask":        refTaskHandle,
	"ListMessageMoveTasks":         refSourceArn,
}

// arnFields is the field count of an SQS queue ARN
// (arn:partition:sqs:region:account:name).
const arnFields = 6

// queueName is the shape of an SQS queue name.
var queueName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}(\.fifo)?$`)

// moveTaskActions are the further actions a message move task operation
// needs on its source (dead-letter) queue, from "Configuring queue
// permissions for dead-letter queue redrive" in the SQS Developer Guide.
//
//nolint:gochecknoglobals // static lookup table
var moveTaskActions = map[string][]string{
	"StartMessageMoveTask":  {"ReceiveMessage", "DeleteMessage", "GetQueueAttributes"},
	"CancelMessageMoveTask": {"ReceiveMessage", "DeleteMessage", "GetQueueAttributes"},
	"ListMessageMoveTasks":  {"GetQueueAttributes"},
}

// queueRequest is the part of a request body IAMChecks reads.
type queueRequest struct {
	QueueURL       string `json:"QueueUrl"`
	QueueName      string `json:"QueueName"`
	SourceArn      string `json:"SourceArn"`
	DestinationArn string `json:"DestinationArn"`
	TaskHandle     string `json:"TaskHandle"`
}

// IAMChecks names the IAM checks of a request from the operation ServeHTTP
// dispatches on: X-Amz-Target, or the Action of a query-protocol request. The
// queue ARN is built in the server's account and
// region from the queue name the request carries; a request that names no
// well-formed queue is evaluated on an unknown resource. A message move task
// operation also needs the redrive actions on its source queue, and
// StartMessageMoveTask needs sqs:SendMessage on the destination: on
// DestinationArn, or on an unknown resource when it is empty and the
// messages go back to their original source queues. An operation the
// handler does not serve returns ok=false, and ServeHTTP answers it with
// UnknownOperationException.
func (*Handler) IAMChecks(r *http.Request, s awsauthz.Scope) ([]awsauthz.Check, bool) {
	op := iamOperation(r)

	ref, ok := queueOps[op]
	if !ok {
		return nil, false
	}

	action := iamService + ":" + strings.TrimSuffix(op, "Batch")
	if ref == refNoResource {
		return awsauthz.Single(action, "*"), true
	}

	req, decoded := iamQueueRequest(r)

	queue, dest := "", ""
	if decoded {
		queue = queueARN(s, requestQueue(ref, &req))
		dest = queueARN(s, queueFromARN(req.DestinationArn))
	}

	checks := awsauthz.Single(action, queue)
	for _, extra := range moveTaskActions[op] {
		checks = append(checks, awsauthz.Check{Action: iamService + ":" + extra, Resource: queue})
	}

	if op == "StartMessageMoveTask" {
		checks = append(checks, awsauthz.Check{Action: iamService + ":SendMessage", Resource: dest})
	}

	return checks, true
}

// iamOperation is the operation a request names: X-Amz-Target, or the form
// Action of a query-protocol request.
func iamOperation(r *http.Request) string {
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		return strings.TrimPrefix(target, targetPrefix)
	}

	if r.ParseForm() != nil {
		return ""
	}

	return r.Form.Get("Action")
}

// iamQueueRequest reads the fields IAMChecks needs from the JSON body, or from
// the form of a query-protocol request, where a queue operation sent to the
// queue URL may leave out QueueUrl. decoded is false when the body does not
// decode.
func iamQueueRequest(r *http.Request) (req queueRequest, decoded bool) {
	if r.Header.Get("X-Amz-Target") != "" {
		decoded = awsauthz.JSONBody(r, &req)

		return req, decoded
	}

	req = queueRequest{
		QueueURL:       r.Form.Get("QueueUrl"),
		QueueName:      r.Form.Get("QueueName"),
		SourceArn:      r.Form.Get("SourceArn"),
		DestinationArn: r.Form.Get("DestinationArn"),
		TaskHandle:     r.Form.Get("TaskHandle"),
	}

	if req.QueueURL == "" {
		req.QueueURL = pathQueueURL(r)
	}

	return req, true
}

// requestQueue is the queue name a request names in the field ref points at.
func requestQueue(ref queueRef, req *queueRequest) string {
	switch ref {
	case refQueueURL:
		_, _, name, _ := driver.SplitQueueURL(req.QueueURL)

		return name
	case refQueueName:
		return req.QueueName
	case refSourceArn:
		return queueFromARN(req.SourceArn)
	case refTaskHandle:
		return queueFromARN(taskSource(req.TaskHandle))
	case refNoResource:
	}

	return ""
}

// queueARN is the ARN of queue name in the server's account and region, or
// "" (unknown) when name is not a queue name.
func queueARN(s awsauthz.Scope, name string) string {
	if !queueName.MatchString(name) {
		return ""
	}

	return s.ARN(iamService, name)
}

// queueFromARN is the queue name of an SQS queue ARN, or "".
func queueFromARN(arn string) string {
	parts := strings.Split(arn, ":")
	if len(parts) != arnFields || parts[0] != "arn" || parts[2] != iamService {
		return ""
	}

	return parts[arnFields-1]
}

// taskSource is the source queue ARN a message move task handle carries
// (base64 JSON, as the provider issues it), or "".
func taskSource(handle string) string {
	raw, err := base64.StdEncoding.DecodeString(handle)
	if err != nil {
		return ""
	}

	var h struct {
		SourceArn string `json:"sourceArn"`
	}

	if json.Unmarshal(raw, &h) != nil {
		return ""
	}

	return h.SourceArn
}
