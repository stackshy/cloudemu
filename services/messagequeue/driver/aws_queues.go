package driver

import "context"

// QueueURLGetter is an OPTIONAL capability, discovered by type assertion: AWS
// SQS answers a queue's URL by its name.
type QueueURLGetter interface {
	GetQueueURL(ctx context.Context, name string) (string, error)
}

// BatchVisibilityEntry changes the visibility timeout of one message.
type BatchVisibilityEntry struct {
	ID                string
	ReceiptHandle     string
	VisibilityTimeout int
}

// BatchVisibilityChanger is an OPTIONAL capability, discovered by type
// assertion: AWS SQS changes the visibility of several messages in one request.
type BatchVisibilityChanger interface {
	ChangeVisibilityBatch(ctx context.Context, queue string, entries []BatchVisibilityEntry) (*BatchDeleteResult, error)
}

// SQSTagger is an OPTIONAL capability, discovered by type assertion: the tags
// of an AWS SQS queue.
type SQSTagger interface {
	TagQueue(ctx context.Context, queueURL string, tags map[string]string) error
	UntagQueue(ctx context.Context, queueURL string, keys []string) error
	ListQueueTags(ctx context.Context, queueURL string) (map[string]string, error)
}

// SQSAttributeSetter is an OPTIONAL capability, discovered by type assertion:
// it sets the attributes of an AWS SQS queue as text, also the ones that are
// not numbers.
type SQSAttributeSetter interface {
	SetQueueAttributesRaw(ctx context.Context, queueURL string, attrs map[string]string) error
}

// DeadLetterSourceLister is an OPTIONAL capability, discovered by type
// assertion: it lists the AWS SQS queues that use a dead-letter queue.
type DeadLetterSourceLister interface {
	ListDeadLetterSourceQueues(ctx context.Context, dlqURL string) ([]string, error)
}

// SQSPermissions is an OPTIONAL capability, discovered by type assertion: the
// statements in the policy of an AWS SQS queue.
type SQSPermissions interface {
	AddPermission(ctx context.Context, queueURL, label string, accountIDs, actions []string) error
	RemovePermission(ctx context.Context, queueURL, label string) error
}

// MessageMover is an OPTIONAL capability, discovered by type assertion: it
// moves the messages of an AWS SQS dead-letter queue back.
type MessageMover interface {
	StartMessageMoveTask(ctx context.Context, sourceARN, destARN string, maxRate int) (string, error)
	CancelMessageMoveTask(ctx context.Context, taskHandle string) (int64, error)
	ListMessageMoveTasks(ctx context.Context, sourceARN string, maxResults int) ([]MessageMoveTask, error)
}
