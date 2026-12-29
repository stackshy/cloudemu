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
