package sqs

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"

	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// maxBatchEntries is the maximum number of entries SQS accepts in a single
// SendMessageBatch/DeleteMessageBatch/ChangeMessageVisibilityBatch request.
const maxBatchEntries = 10

// SQS numeric queue-attribute ranges (inclusive), per the SQS API reference.
const (
	minVisibilityTimeout = 0
	maxVisibilityTimeout = 43200
	minDelaySeconds      = 0
	maxDelaySeconds      = 900
	minRetentionPeriod   = 60
	maxRetentionPeriod   = 1209600
	minMessageSizeBytes  = 1024
	maxMessageSizeBytes  = 1048576
	minWaitTimeSeconds   = 0
	maxWaitTimeSeconds   = 20
	minKmsDataKeyReuse   = 60
	maxKmsDataKeyReuse   = 86400
)

// queueAttrOperation identifies whether a queue-attribute request creates a
// queue or updates an existing one. Some attributes are only valid at creation.
type queueAttrOperation uint8

const (
	queueAttrOpCreate queueAttrOperation = iota
	queueAttrOpSet
)

// queueAttribute describes one attribute accepted by CreateQueue /
// SetQueueAttributes. Numeric attributes carry their inclusive bounds;
// string/enum attributes leave hasRange false. fifoOnly marks attributes SQS
// only recognizes on FIFO queues; createOnly marks attributes accepted at
// CreateQueue but rejected by SetQueueAttributes.
type queueAttribute struct {
	name       string
	min, max   int
	hasRange   bool
	fifoOnly   bool
	createOnly bool
}

// queueAttributes is the static allow-list of SQS queue attributes.
//
//nolint:gochecknoglobals // package-level read-only allow-list of SQS queue attributes
var queueAttributes = []queueAttribute{
	{name: attrDelaySeconds, min: minDelaySeconds, max: maxDelaySeconds, hasRange: true},
	{name: attrMaximumMessageSize, min: minMessageSizeBytes, max: maxMessageSizeBytes, hasRange: true},
	{name: attrMessageRetentionPeriod, min: minRetentionPeriod, max: maxRetentionPeriod, hasRange: true},
	{name: attrPolicy},
	{name: attrReceiveMessageWaitTimeSeconds, min: minWaitTimeSeconds, max: maxWaitTimeSeconds, hasRange: true},
	{name: attrVisibilityTimeout, min: minVisibilityTimeout, max: maxVisibilityTimeout, hasRange: true},
	{name: attrRedrivePolicy},
	{name: attrRedriveAllowPolicy},
	{name: attrKmsMasterKeyID},
	{name: attrKmsDataKeyReusePeriodSeconds, min: minKmsDataKeyReuse, max: maxKmsDataKeyReuse, hasRange: true},
	{name: attrSqsManagedSseEnabled},
	{name: attrFifoQueue, createOnly: true},
	{name: attrContentBasedDeduplication, fifoOnly: true},
	{name: attrDeduplicationScope, fifoOnly: true},
	{name: attrFifoThroughputLimit, fifoOnly: true},
}

// queueAttributeIndex gives O(1) name lookup over queueAttributes so the
// validator does not scan the slice for every attribute.
//
//nolint:gochecknoglobals // read-only lookup table built once at init
var queueAttributeIndex = func() map[string]queueAttribute {
	idx := make(map[string]queueAttribute, len(queueAttributes))
	for _, a := range queueAttributes {
		idx[a.name] = a
	}
	return idx
}()

// validateBatchEntryIDs enforces the structural constraints SQS applies to every
// batch request before any entry is processed: the batch must be non-empty, hold
// at most 10 entries, and use distinct entry Ids. It writes the matching SQS
// error (EmptyBatchRequest / TooManyEntriesInBatchRequest / BatchEntryIdsNotDistinct)
// and reports false when the batch is rejected, so callers enqueue nothing.
func validateBatchEntryIDs(w http.ResponseWriter, ids []string) bool {
	if len(ids) == 0 {
		awsjson.WriteErrorQueryCompat(w, http.StatusBadRequest, "EmptyBatchRequest", errQueryCodeEmptyBatchRequest,
			"The batch request doesn't contain any entries.")

		return false
	}

	if len(ids) > maxBatchEntries {
		awsjson.WriteErrorQueryCompat(w, http.StatusBadRequest, "TooManyEntriesInBatchRequest", errQueryCodeTooManyBatchEntries,
			fmt.Sprintf("Maximum number of entries per request are %d. You have sent %d.", maxBatchEntries, len(ids)))

		return false
	}

	seen := make(map[string]struct{}, len(ids))

	for _, id := range ids {
		if _, dup := seen[id]; dup {
			awsjson.WriteErrorQueryCompat(w, http.StatusBadRequest, "BatchEntryIdsNotDistinct", errQueryCodeBatchIDsNotDistinct,
				fmt.Sprintf("Id %s repeated.", id))

			return false
		}

		seen[id] = struct{}{}
	}

	return true
}

// validateQueueAttributes rejects unknown or inapplicable attribute names
// with InvalidAttributeName and out-of-range numeric values with
// InvalidAttributeValue (both HTTP 400), matching real SQS CreateQueue and
// SetQueueAttributes. op reports the operation; fifo reports whether the target
// queue is a FIFO queue. It reports false when the request is rejected.
func validateQueueAttributes(w http.ResponseWriter, attrs map[string]string, op queueAttrOperation, fifo bool) bool {
	names := slices.Sorted(maps.Keys(attrs))

	for _, name := range names {
		rule, ok := queueAttributeIndex[name]
		if !ok {
			awsjson.WriteError(w, http.StatusBadRequest, "InvalidAttributeName", fmt.Sprintf("Unknown Attribute %s.", name))

			return false
		}

		if (rule.createOnly && op != queueAttrOpCreate) || (rule.fifoOnly && !fifo) {
			awsjson.WriteError(w, http.StatusBadRequest, "InvalidAttributeName", fmt.Sprintf("Unknown Attribute %s.", name))

			return false
		}

		if !rule.hasRange {
			continue
		}

		n, err := strconv.Atoi(attrs[name])
		if err != nil || n < rule.min || n > rule.max {
			awsjson.WriteError(w, http.StatusBadRequest, "InvalidAttributeValue",
				fmt.Sprintf("Invalid value for the parameter %s.", name))

			return false
		}
	}

	return true
}
