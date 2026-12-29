package sqs

import (
	"maps"
	"slices"
	"strconv"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const (
	// SQS queue attribute names, per the CreateQueue/SetQueueAttributes API.
	attrContentBasedDeduplication     = "ContentBasedDeduplication"
	attrDelaySeconds                  = "DelaySeconds"
	attrDeduplicationScope            = "DeduplicationScope"
	attrFifoQueue                     = "FifoQueue"
	attrFifoThroughputLimit           = "FifoThroughputLimit"
	attrKmsDataKeyReusePeriodSeconds  = "KmsDataKeyReusePeriodSeconds"
	attrKmsMasterKeyID                = "KmsMasterKeyId"
	attrMaximumMessageSize            = "MaximumMessageSize"
	attrMessageRetentionPeriod        = "MessageRetentionPeriod"
	attrPolicy                        = "Policy"
	attrReceiveMessageWaitTimeSeconds = "ReceiveMessageWaitTimeSeconds"
	attrRedriveAllowPolicy            = "RedriveAllowPolicy"
	attrRedrivePolicy                 = "RedrivePolicy"
	attrSqsManagedSseEnabled          = "SqsManagedSseEnabled"
	attrVisibilityTimeout             = "VisibilityTimeout"
)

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

// validateBatch checks the ids of a batch request before any entry is
// processed: SQS takes 1 to 10 entries with distinct ids, or refuses them all.
func validateBatch[E any](entries []E, id func(*E) string) error {
	if len(entries) == 0 {
		return errors.NewReason(errors.InvalidArgument, "EmptyBatchRequest", "The batch request doesn't contain any entries.")
	}

	if len(entries) > driver.MaxBatchSize {
		return errors.NewReasonf(errors.InvalidArgument, "TooManyEntriesInBatchRequest",
			"Maximum number of entries per request are %d. You have sent %d.", driver.MaxBatchSize, len(entries))
	}

	seen := make(map[string]struct{}, len(entries))

	for i := range entries {
		entryID := id(&entries[i])
		if _, dup := seen[entryID]; dup {
			return errors.NewReasonf(errors.InvalidArgument, "BatchEntryIdsNotDistinct", "Id %s repeated.", entryID)
		}

		seen[entryID] = struct{}{}
	}

	return nil
}

// applies reports whether op can set the attribute on such a queue.
func (r *queueAttribute) applies(op queueAttrOperation, fifo bool) bool {
	return (!r.createOnly || op == queueAttrOpCreate) && (!r.fifoOnly || fifo)
}

// validateQueueAttributes rejects unknown or inapplicable attribute names with
// InvalidAttributeName and out-of-range numeric values with
// InvalidAttributeValue. fifo reports whether the target queue is a FIFO queue.
func validateQueueAttributes(attrs map[string]string, op queueAttrOperation, fifo bool) error {
	for _, name := range slices.Sorted(maps.Keys(attrs)) {
		rule, ok := queueAttributeIndex[name]
		if !ok || !rule.applies(op, fifo) {
			return errors.NewReasonf(errors.InvalidArgument, "InvalidAttributeName", "Unknown Attribute %s.", name)
		}

		if !rule.hasRange {
			continue
		}

		if n, err := strconv.Atoi(attrs[name]); err != nil || n < rule.min || n > rule.max {
			return errors.NewReasonf(errors.InvalidArgument, "InvalidAttributeValue", "Invalid value for the parameter %s.", name)
		}
	}

	return nil
}

// validateSystemAttributes allows the one message system attribute SQS has.
func validateSystemAttributes(attrs map[string]driver.MessageAttributeValue) error {
	for _, name := range slices.Sorted(maps.Keys(attrs)) {
		if name != "AWSTraceHeader" {
			return errors.New(errors.InvalidArgument, "Message system attribute name '"+name+
				"' is invalid. The only valid message system attribute is 'AWSTraceHeader'.")
		}

		if dt := attrs[name].DataType; dt != "" && dt != attrTypeString {
			return errors.New(errors.InvalidArgument, "The message system attribute '"+name+"' must have data type 'String'.")
		}
	}

	return nil
}
