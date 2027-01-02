// Package driver defines the interface for message queue service implementations.
package driver

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
)

// Reasons of the errors below: the SQS error codes.
const (
	ReasonMissingParameter       = "MissingParameter"
	ReasonInvalidMessageContents = "InvalidMessageContents"
)

// ErrMissingParameter is returned by SendMessage when the message body is
// empty. Real SQS rejects that as MissingParameter, not InvalidParameterValue.
// It carries InvalidArgument so generic handling still sees a bad request,
// and its reason is the SQS error code.
//
//nolint:revive // exact SQS MissingParameter wording, surfaced verbatim to the SDK
var ErrMissingParameter = errors.NewReason(errors.InvalidArgument, ReasonMissingParameter,
	"The request must contain the parameter MessageBody.")

// ErrMissingMessageGroupID is returned by SendMessage when a FIFO queue gets a
// message with no MessageGroupId. Real SQS reports it as MissingParameter.
//
//nolint:revive // exact SQS MissingParameter wording, surfaced verbatim to the SDK
var ErrMissingMessageGroupID = errors.NewReason(errors.InvalidArgument, ReasonMissingParameter,
	"The request must contain the parameter MessageGroupId.")

// ErrInvalidMessageContents is returned by SendMessage when the body holds a
// character outside the set SQS allows, or is not valid UTF-8. Real SQS
// reports it as InvalidMessageContents. It carries InvalidArgument for the
// same reason as ErrMissingParameter.
var ErrInvalidMessageContents = errors.NewReason(errors.InvalidArgument, ReasonInvalidMessageContents,
	"Invalid binary character was found in the message body, the set of allowed characters is "+
		"#x9 | #xA | #xD | #x20 to #xD7FF | #xE000 to #xFFFD | #x10000 to #x10FFFF")

// MaxBatchSize is the maximum number of entries allowed in a batch operation.
const MaxBatchSize = 10

// QueueConfig describes a message queue to create.
type QueueConfig struct {
	Name              string
	FIFO              bool
	DelaySeconds      int
	VisibilityTimeout int // seconds
	MaxMessageSize    int
	MessageRetention  int // seconds
	Tags              map[string]string
	DeadLetterQueue   *DeadLetterConfig
	// DeadLetterOnExpiration moves a message to the dead-letter queue when its
	// TTL elapses instead of silently dropping it (Azure Service Bus'
	// deadLetteringOnMessageExpiration). Requires DeadLetterQueue to be set;
	// ignored by non-Azure providers.
	DeadLetterOnExpiration bool

	// RequiresDuplicateDetection enables Azure Service Bus duplicate detection: a
	// send whose MessageId (SystemProperties["MessageId"]) matches one seen within
	// DuplicateDetectionWindow is silently accepted but not re-enqueued. Distinct
	// from FIFO/DeduplicationID dedup; ignored by non-Azure providers.
	RequiresDuplicateDetection bool
	// DuplicateDetectionWindow is the look-back window for
	// RequiresDuplicateDetection. Zero falls back to the provider default (Service
	// Bus: 10 minutes).
	DuplicateDetectionWindow time.Duration

	// RequiresSession enables Azure Service Bus sessions on the entity: every
	// message must carry a SessionId, and messages are consumed per session. It is
	// immutable after create. Ignored by non-Azure providers.
	RequiresSession bool

	// AWS SQS extras (ignored by non-AWS providers).

	// Attributes are the queue attributes as the CreateQueue request states them.
	// SQS checks their names and ranges; their values come in the typed fields.
	Attributes map[string]string

	ReceiveMessageWaitTimeSeconds int
	ContentBasedDeduplication     bool
	RedrivePolicy                 string // raw JSON, echoed by GetQueueAttributes
	// RedriveAllowPolicy is the raw JSON DLQ redrive-permission document
	// (redrivePermission=allowAll|denyAll|byQueue + sourceQueueArns). It is
	// persisted and echoed by GetQueueAttributes.
	RedriveAllowPolicy string
	// Policy is the queue's access-policy JSON document, accepted at CreateQueue
	// and echoed by GetQueueAttributes.
	Policy string
	// KmsMasterKeyID selects SSE-KMS for the queue (the KMS key id/alias). Setting
	// it is mutually exclusive with SqsManagedSseEnabled.
	KmsMasterKeyID string
	// KmsDataKeyReusePeriodSeconds is the SSE-KMS data-key reuse window in seconds
	// (60-86400). Zero falls back to the SQS default of 300.
	KmsDataKeyReusePeriodSeconds int
	// SqsManagedSseEnabled selects SSE-SQS (SQS-owned keys). Mutually exclusive
	// with KmsMasterKeyID.
	SqsManagedSseEnabled bool
	// DeduplicationScope (FIFO only) is "queue" (default) or "messageGroup".
	DeduplicationScope string
	// FifoThroughputLimit (FIFO only) is "perQueue" (default) or "perMessageGroupId".
	FifoThroughputLimit string
	// VisibilityTimeoutSet reports that VisibilityTimeout was supplied explicitly,
	// so the AWS provider can distinguish an explicit 0 (kept as 0) from an
	// omitted value (defaulted to 30). The wire handler sets it from attribute
	// presence; the typed Go API leaves it false, where 0 means "use the default".
	VisibilityTimeoutSet bool

	// Metadata is Azure Queue Storage's user metadata (the x-ms-meta-* headers on
	// Create Queue), persisted so Get Queue Metadata / Get Properties returns it.
	// Ignored by non-Azure providers.
	Metadata map[string]string
}

// DeadLetterConfig configures a dead-letter queue for failed messages.
type DeadLetterConfig struct {
	TargetQueueURL  string
	MaxReceiveCount int // move to DLQ after this many receives
}

// QueueInfo describes a message queue.
type QueueInfo struct {
	URL                string
	ARN                string
	Name               string
	FIFO               bool
	ApproxMessageCount int
	Tags               map[string]string
}

// MessageAttributeValue is a typed user message attribute (SQS MessageAttributes).
type MessageAttributeValue struct {
	DataType    string
	StringValue string
	BinaryValue []byte
}

// SendMessageInput configures a message send operation.
type SendMessageInput struct {
	QueueURL     string
	Body         string
	DelaySeconds int
	// DelaySecondsSet reports that DelaySeconds was supplied explicitly, so an
	// explicit 0 overrides the queue's default delay. The SQS wire handler
	// sets it. The typed Go API leaves it false, where 0 means "use the
	// queue default". Ignored by non-AWS providers.
	DelaySecondsSet bool
	GroupID         string // FIFO only
	DeduplicationID string // FIFO only
	Attributes      map[string]string
	// MessageAttributes are typed user attributes (AWS SQS). Non-AWS providers ignore them.
	MessageAttributes map[string]MessageAttributeValue
	// SystemAttributes are SQS message system attributes (AWS SQS; the only
	// supported key is AWSTraceHeader). Non-AWS providers ignore them.
	SystemAttributes map[string]MessageAttributeValue
	// MessageTTLSeconds is Azure Queue Storage's per-message time-to-live (Put
	// Message's messagettl query parameter), in seconds. nil means the caller
	// didn't specify one; a negative value means the message never expires.
	// Ignored by non-Azure providers.
	MessageTTLSeconds *int
	// SystemProperties carries Azure Service Bus brokered-message system
	// properties (MessageId, CorrelationId, SessionId, Label, ReplyTo, To,
	// ReplyToSessionId, ContentType) so they survive a send/receive round-trip.
	// Ignored by non-Azure providers.
	SystemProperties map[string]string
	// ScheduledEnqueueTime is Azure Service Bus's ScheduledEnqueueTimeUtc: the
	// message stays invisible until this instant, measured on the provider's
	// clock. The zero value means no schedule. Ignored by non-Azure providers.
	ScheduledEnqueueTime time.Time
	// SenderID is the IAM unique id of the caller that sent the message (an
	// IAM user id, or "<role id>:<session name>" for an assumed role), which
	// AWS SQS returns as the SenderId message system attribute. The SQS wire
	// handler resolves it from the request's credentials; empty means no
	// caller principal is known and the account id is used. Ignored by
	// non-AWS providers.
	SenderID string
}

// SendMessageOutput is the result of sending a message.
type SendMessageOutput struct {
	MessageID      string
	SequenceNumber string // FIFO only
	// ExpiresAt is the message's absolute expiration time, as resolved from
	// MessageTTLSeconds (Azure Queue Storage). Providers that don't track
	// per-message TTL leave it zero.
	ExpiresAt time.Time
	// PopReceipt is the pop receipt minted for the just-enqueued message (Azure
	// Queue Storage Put Message), usable to delete or update the message before
	// its first dequeue. Providers that don't issue enqueue-time receipts leave
	// it empty.
	PopReceipt string
	// InsertedAt and VisibleAt are when the message was enqueued and when it
	// first becomes visible (Azure Queue Storage InsertionTime and
	// TimeNextVisible). Providers that don't track them leave them zero.
	InsertedAt time.Time
	VisibleAt  time.Time
}

// ReceiveMessageInput configures a message receive operation.
type ReceiveMessageInput struct {
	QueueURL          string
	MaxMessages       int
	WaitTimeSeconds   int
	VisibilityTimeout int

	// The ...Set flags report that the matching field was supplied
	// explicitly. The SQS wire handler sets them, so the AWS provider can
	// tell an explicit 0 from an omitted value. An explicit
	// MaxNumberOfMessages of 0 is rejected, and an explicit 0 for
	// WaitTimeSeconds or VisibilityTimeout overrides the queue default. The
	// typed Go API leaves them false, where 0 means "use the default".
	MaxMessagesSet       bool
	WaitTimeSecondsSet   bool
	VisibilityTimeoutSet bool
}

// Message is a received message.
type Message struct {
	MessageID     string
	ReceiptHandle string
	Body          string
	Attributes    map[string]string
	GroupID       string
	// MessageAttributes are typed user attributes (AWS SQS).
	MessageAttributes map[string]MessageAttributeValue
	// SystemAttributes are SQS system attributes (SentTimestamp, ApproximateReceiveCount, SenderId, ...).
	SystemAttributes map[string]string
	// SequenceNumber is set for FIFO messages.
	SequenceNumber string
	// ReceiveCount is the number of times this message has been received. Azure
	// Queue Storage surfaces it as DequeueCount; providers that don't track it
	// leave it zero.
	ReceiveCount int
	// ExpiresAt is the message's absolute expiration time (Azure Queue Storage's
	// per-message TTL). Providers that don't track per-message TTL leave it zero.
	ExpiresAt time.Time
	// InsertedAt is the message's enqueue time, surfaced by Azure Queue Storage as
	// InsertionTime. Providers that don't track it leave it zero.
	InsertedAt time.Time
	// SystemProperties carries Azure Service Bus brokered-message system
	// properties preserved from the send (see SendMessageInput.SystemProperties).
	SystemProperties map[string]string
	// EnqueuedAt is when the message entered the entity (Azure Service Bus
	// EnqueuedTimeUtc: the send time, or the scheduled enqueue time). Providers
	// that don't track it leave it zero.
	EnqueuedAt time.Time
	// LockedUntil is when the receive lock on the message expires (Azure
	// Service Bus LockedUntilUtc). Providers that don't track it leave it zero.
	LockedUntil time.Time
}

// BatchSendEntry represents a single message in a batch send.
type BatchSendEntry struct {
	ID           string
	Body         string
	DelaySeconds int
	// DelaySecondsSet has the same meaning as on SendMessageInput.
	DelaySecondsSet   bool
	GroupID           string
	DeduplicationID   string
	Attributes        map[string]string
	MessageAttributes map[string]MessageAttributeValue
	// SystemAttributes are SQS message system attributes (AWS SQS; the only
	// supported key is AWSTraceHeader).
	SystemAttributes map[string]MessageAttributeValue
	// SenderID has the same meaning as on SendMessageInput.
	SenderID string
}

// BatchSendResult is the result of a batch send.
type BatchSendResult struct {
	Successful []BatchSendResultEntry
	Failed     []BatchSendFailEntry
}

// BatchSendResultEntry is a successful batch entry.
type BatchSendResultEntry struct {
	ID             string
	MessageID      string
	SequenceNumber string // FIFO only
}

// BatchSendFailEntry is a failed batch entry.
type BatchSendFailEntry struct {
	ID      string
	Code    string
	Message string
}

// BatchDeleteEntry represents a message to delete in batch.
type BatchDeleteEntry struct {
	ID            string
	ReceiptHandle string
}

// BatchDeleteResult is the result of a batch delete.
type BatchDeleteResult struct {
	Successful []string // entry IDs
	Failed     []BatchSendFailEntry
}

// ReceiveOptions configures a receive operation.
type ReceiveOptions struct {
	MaxMessages       int
	WaitTimeSeconds   int // long polling: 0 = short poll, >0 = check once
	VisibilityTimeout int // override queue default
}

// QueueAttributes describes queue attributes.
type QueueAttributes struct {
	DelaySeconds               int
	MaximumMessageSize         int
	MessageRetentionPeriod     int // seconds
	VisibilityTimeout          int // seconds
	ApproximateMessageCount    int
	ApproximateNotVisibleCount int
	CreatedAt                  time.Time
	LastModifiedAt             time.Time
	FifoQueue                  bool
	ContentBasedDeduplication  bool
	RedrivePolicy              string // JSON string pointing to DLQ
	RedriveAllowPolicy         string // JSON DLQ redrive-permission document

	ReceiveMessageWaitTimeSeconds int
	ApproximateDelayedCount       int
	Policy                        string
	KmsMasterKeyID                string
	// KmsDataKeyReusePeriodSeconds is the SSE-KMS data-key reuse window (seconds);
	// meaningful only when KmsMasterKeyID is set.
	KmsDataKeyReusePeriodSeconds int
	// SqsManagedSseEnabled reports whether SSE-SQS (SQS-owned keys) is enabled.
	SqsManagedSseEnabled bool
	// DeduplicationScope and FifoThroughputLimit are FIFO-only high-throughput
	// attributes ("queue"/"messageGroup" and "perQueue"/"perMessageGroupId").
	DeduplicationScope  string
	FifoThroughputLimit string
}

// MessageMoveTask describes an SQS dead-letter-queue redrive task, as reported
// by StartMessageMoveTask / ListMessageMoveTasks. It is an AWS-specific concept
// (not part of the portable MessageQueue interface); only the AWS provider
// populates it, and the SQS wire handler type-asserts for the optional
// interface that returns it.
type MessageMoveTask struct {
	TaskHandle                   string
	SourceARN                    string
	DestinationARN               string
	MaxNumberOfMessagesPerSecond int
	Status                       string // AWS SQS task status, e.g. RUNNING, COMPLETED, FAILED
	ApproxMessagesMoved          int64
	ApproxMessagesToMove         int64
	FailureReason                string
	StartedAt                    time.Time
}

// AzureQueueMessage is a message returned by the Azure-specific Peek surface. It
// is a non-destructive read: no pop receipt is issued and visibility is
// unchanged.
type AzureQueueMessage struct {
	MessageID    string
	Body         string
	ReceiveCount int
	InsertedAt   time.Time
	ExpiresAt    time.Time
}

// AzureUpdateMessageResult is the outcome of an Azure Update Message call: a
// fresh pop receipt and the time the message will next become visible.
type AzureUpdateMessageResult struct {
	PopReceipt      string
	TimeNextVisible time.Time
}

// AzureQueueMetadata carries the queue properties Get Queue Metadata reports.
type AzureQueueMetadata struct {
	ApproximateMessageCount int
	Metadata                map[string]string
}

// AzureQueueStorage is the Azure-specific Queue Storage data-plane surface,
// kept off the cross-cloud MessageQueue interface (Peek, message content/
// visibility Update, and queue metadata are Azure Queue Storage concepts a
// provider opts into). The wire handler reaches it by type assertion, mirroring
// the AWS-specific message-move surface on the SQS side.
type AzureQueueStorage interface {
	// DequeueMessages retrieves up to maxMessages visible messages, hiding them
	// for visibilityTimeout seconds and issuing a pop receipt per message. It
	// respects Azure Queue Storage's max of 32 messages per call (distinct from
	// Service Bus's receive cap).
	DequeueMessages(ctx context.Context, queueURL string, maxMessages, visibilityTimeout int) ([]Message, error)
	// PeekMessages returns up to maxMessages visible messages without altering
	// their visibility or issuing pop receipts.
	PeekMessages(ctx context.Context, queueURL string, maxMessages int) ([]AzureQueueMessage, error)
	// UpdateMessage updates a message's content (when body is non-nil) and its
	// visibility timeout, returning a new pop receipt. The supplied popReceipt
	// must match the message's current receipt.
	UpdateMessage(
		ctx context.Context, queueURL, messageID, popReceipt string, visibilityTimeout int, body *string,
	) (AzureUpdateMessageResult, error)
	// DeleteStorageMessage deletes the message with this id and pop receipt.
	// It returns NotFound if no message has the two together.
	DeleteStorageMessage(ctx context.Context, queueURL, messageID, popReceipt string) error
	// GetQueueMetadata reports the approximate message count and user metadata.
	GetQueueMetadata(ctx context.Context, queueURL string) (AzureQueueMetadata, error)
	// SetQueueMetadata replaces the queue's user metadata.
	SetQueueMetadata(ctx context.Context, queueURL string, metadata map[string]string) error
	// StorageQueueURL returns the URL of the queue stored under name, or
	// NotFound.
	StorageQueueURL(name string) (string, error)
	// CheckStorageQueueName refuses a name Queue Storage does not allow.
	CheckStorageQueueName(name string) error
	// CheckStorageQueueAgain judges a create of a queue that exists: it is
	// refused unless the metadata is the queue's own.
	CheckStorageQueueAgain(queueURL string, metadata map[string]string) error
	// CheckPopReceipt refuses a message request without a pop receipt.
	CheckPopReceipt(popReceipt string) error
	// StorageMessageTTL returns the time to live in seconds of a message whose
	// request named ttl (nil when it named none); -1 is never.
	StorageMessageTTL(ttl *int) (int, error)
}

// AzureSessionQueue is the optional Azure Service Bus session surface, discovered
// by type assertion on a MessageQueue backend (only the Azure Mock implements
// it). Service Bus sessions have no real REST data plane: real SDKs drive
// sessions over AMQP, so the receive side here is a CloudEmu REST extension that
// lets a REST client exercise the session model; the send-side enforcement it
// pairs with is faithful to real Azure.
type AzureSessionQueue interface {
	// ReceiveSession returns up to maxMessages currently-visible messages for a
	// session in FIFO order and acquires or refreshes the session lock for
	// lockOwner (for lockSecs seconds). An empty sessionID means accept the next
	// unlocked session that has a visible message; the accepted session id is
	// returned. peekLock=false completes the messages immediately (receive-and-
	// delete).
	ReceiveSession(
		ctx context.Context, queueURL, sessionID, lockOwner string, maxMessages, lockSecs int, peekLock bool,
	) (acceptedSession string, messages []Message, err error)
	// GetSessionState and SetSessionState read and write a session's opaque state.
	GetSessionState(ctx context.Context, queueURL, sessionID string) (string, error)
	SetSessionState(ctx context.Context, queueURL, sessionID, state string) error
	// RenewSessionLock extends the session lock held by lockOwner.
	RenewSessionLock(ctx context.Context, queueURL, sessionID, lockOwner string, lockSecs int) error
}

// MessageQueue is the interface that message queue provider implementations must satisfy.
//
//cloudemu:primary
type MessageQueue interface {
	CreateQueue(ctx context.Context, config QueueConfig) (*QueueInfo, error)
	DeleteQueue(ctx context.Context, url string) error
	GetQueueInfo(ctx context.Context, url string) (*QueueInfo, error)
	ListQueues(ctx context.Context, prefix string) ([]QueueInfo, error)

	SendMessage(ctx context.Context, input SendMessageInput) (*SendMessageOutput, error)
	ReceiveMessages(ctx context.Context, input ReceiveMessageInput) ([]Message, error)
	DeleteMessage(ctx context.Context, queueURL, receiptHandle string) error
	ChangeVisibility(ctx context.Context, queueURL, receiptHandle string, timeout int) error

	// Batch operations
	SendMessageBatch(ctx context.Context, queue string, entries []BatchSendEntry) (*BatchSendResult, error)
	DeleteMessageBatch(ctx context.Context, queue string, entries []BatchDeleteEntry) (*BatchDeleteResult, error)

	// Enhanced receive with options
	ReceiveMessagesWithOptions(ctx context.Context, queue string, opts ReceiveOptions) ([]Message, error)

	// Queue attributes
	GetQueueAttributes(ctx context.Context, queue string) (*QueueAttributes, error)
	SetQueueAttributes(ctx context.Context, queue string, attrs map[string]int) error

	// Purge
	PurgeQueue(ctx context.Context, queue string) error
}

// AzureQueueAccounts knows the storage account queues are in.
type AzureQueueAccounts interface {
	// AccountName returns account, or the name of the default account when it
	// is empty.
	AccountName(account string) string
}
