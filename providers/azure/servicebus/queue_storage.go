package servicebus

import (
	"context"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// Compile-time check that Mock implements the Azure-specific queue surface.
var _ driver.AzureQueueStorage = (*Mock)(nil)

// maxQueueStorageMessages is the maximum number of messages Azure Queue Storage
// returns from a single Get Messages or Peek Messages call. This differs from
// Service Bus's receive cap, so Queue Storage clamps against its own limit.
const maxQueueStorageMessages = 32

// clampQueueStorageMessages bounds a requested message count to Azure Queue
// Storage's [1, 32] range, defaulting to 1 when unset or non-positive.
func clampQueueStorageMessages(maxMessages int) int {
	if maxMessages <= 0 {
		return 1
	}

	if maxMessages > maxQueueStorageMessages {
		return maxQueueStorageMessages
	}

	return maxMessages
}

// DequeueMessages retrieves up to maxMessages visible messages, hiding each for
// visibilityTimeout seconds and issuing a fresh pop receipt (Azure Get Messages).
func (m *Mock) DequeueMessages(
	ctx context.Context, queueURL string, maxMessages, visibilityTimeout int,
) ([]driver.Message, error) {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	return m.receive(ctx, qd, clampQueueStorageMessages(maxMessages), visibilityTimeout, nil), nil
}

// computeExpiry resolves a message's absolute expiration time from the
// caller-supplied Azure Queue Storage TTL (Put Message's messagettl,
// SendMessageInput.MessageTTLSeconds). A nil pointer means the caller didn't
// specify a TTL (Service Bus queues never set this field, so they keep their
// existing no-expiry behavior); a negative value is Azure's "never expire"
// sentinel. Both map to the zero time.Time, the internal "does not expire"
// marker isMessageExpired checks for, as does a TTL beyond the longest Duration.
func computeExpiry(now time.Time, ttlSeconds *int) time.Time {
	if ttlSeconds == nil || *ttlSeconds < 0 || *ttlSeconds >= maxDurationSeconds {
		return time.Time{}
	}

	return now.Add(seconds(*ttlSeconds))
}

// isMessageExpired reports whether msg's TTL has elapsed. A zero ExpiresAt
// means the message never expires.
func isMessageExpired(msg *sbMessage, now time.Time) bool {
	return !msg.ExpiresAt.IsZero() && !msg.ExpiresAt.After(now)
}

// PeekMessages returns up to maxMessages visible messages without changing
// their visibility or issuing pop receipts (Azure Peek Messages).
func (m *Mock) PeekMessages(_ context.Context, queueURL string, maxMessages int) ([]driver.AzureQueueMessage, error) {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	limit := clampQueueStorageMessages(maxMessages)
	now := m.opts.Clock.Now()

	var messages []*sbMessage

	// Expired messages are dropped on read, like the lazy TTL of Cosmos DB,
	// rather than swept by a background job.
	_ = qd.rt.Mutate(func(r *queueRuntime) error {
		r.ownMessages()
		r.messages = slices.DeleteFunc(r.messages, func(msg *sbMessage) bool { return isMessageExpired(msg, now) })
		messages = r.messages

		return nil
	})

	out := make([]driver.AzureQueueMessage, 0, limit)

	for _, msg := range messages {
		if len(out) >= limit {
			break
		}

		if msg.VisibleAt.After(now) {
			continue
		}

		out = append(out, driver.AzureQueueMessage{
			MessageID:    msg.ID,
			Body:         msg.Body,
			ReceiveCount: msg.ReceiveCount,
			InsertedAt:   msg.SentAt,
			ExpiresAt:    msg.ExpiresAt,
		})
	}

	return out, nil
}

// UpdateMessage updates a dequeued message's content and visibility, returning a
// fresh pop receipt (Azure Update Message). The supplied pop receipt must match
// the message's current receipt.
func (m *Mock) UpdateMessage(
	_ context.Context, queueURL, messageID, popReceipt string, visibilityTimeout int, body *string,
) (driver.AzureUpdateMessageResult, error) {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return driver.AzureUpdateMessageResult{}, cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	var result driver.AzureUpdateMessageResult

	err := qd.rt.Mutate(func(r *queueRuntime) error {
		i := slices.IndexFunc(r.messages, func(msg *sbMessage) bool {
			return msg.ID == messageID && msg.ReceiptHandle == popReceipt
		})
		if i < 0 {
			return cerrors.Newf(
				cerrors.NotFound, "message %q with the specified pop receipt was not found", messageID,
			)
		}

		r.ownMessages()

		msg := r.updateMessage(i, func(msg *sbMessage) {
			if body != nil {
				msg.Body = *body
			}

			msg.VisibleAt = m.opts.Clock.Now().Add(seconds(visibilityTimeout))
			msg.ReceiptHandle = idgen.SyntheticGUID(idgen.GenerateID("sb-lock-"))
		})

		result = driver.AzureUpdateMessageResult{PopReceipt: msg.ReceiptHandle, TimeNextVisible: msg.VisibleAt}

		return nil
	})

	return result, err
}

// GetQueueMetadata reports the approximate visible-message count and the queue's
// user metadata (Azure Get Queue Metadata).
func (m *Mock) GetQueueMetadata(_ context.Context, queueURL string) (driver.AzureQueueMetadata, error) {
	qd, ok := m.queues.Get(queueURL)
	if !ok {
		return driver.AzureQueueMetadata{}, cerrors.Newf(cerrors.NotFound, "queue %q not found", queueURL)
	}

	// x-ms-approximate-messages-count reflects the total messages in the queue,
	// counting both visible and invisible (in-flight) messages; it ignores
	// message visibility. See Get Queue Metadata (Azure Queue Storage) docs.
	count := len(qd.rt.Load().messages)

	meta := make(map[string]string, len(qd.metadata))
	for k, v := range qd.metadata {
		meta[k] = v
	}

	return driver.AzureQueueMetadata{ApproximateMessageCount: count, Metadata: meta}, nil
}

// SetQueueMetadata replaces the queue's user metadata (Azure Set Queue Metadata).
func (m *Mock) SetQueueMetadata(_ context.Context, queueURL string, metadata map[string]string) error {
	meta := make(map[string]string, len(metadata))
	for k, v := range metadata {
		meta[k] = v
	}

	return m.editQueue(queueURL, func(qd *queueData) { qd.metadata = meta })
}
