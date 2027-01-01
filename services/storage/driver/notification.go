package driver

import "context"

// Notification target kinds for a bucket-notification configuration.
const (
	NotifyQueue  = "queue"
	NotifyTopic  = "topic"
	NotifyLambda = "lambda"
)

// NotificationFilterRule is one S3Key name-filter rule of a bucket notification:
// Name is "prefix" or "suffix", Value the object-key fragment to match.
type NotificationFilterRule struct {
	Name  string
	Value string
}

// BucketNotification is one S3 bucket-notification target: an SQS queue, SNS
// topic, or Lambda function that receives events whose names match one of Events
// and whose object key satisfies every S3Key filter rule.
type BucketNotification struct {
	ID      string
	Target  string // NotifyQueue / NotifyTopic / NotifyLambda
	ARN     string
	Events  []string
	Filters []NotificationFilterRule
}

// BucketNotifications is an OPTIONAL capability, discovered by type assertion:
// the event notifications of an AWS S3 bucket.
type BucketNotifications interface {
	PutBucketNotification(ctx context.Context, bucket string, configs []BucketNotification) error
	GetBucketNotification(ctx context.Context, bucket string) ([]BucketNotification, error)
}
