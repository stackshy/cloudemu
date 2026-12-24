package sqs

import (
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const (
	attrAll  = "All"
	attrTrue = "true"
	// systemAttributeAWSTraceHeader is the only message system attribute SQS supports.
	systemAttributeAWSTraceHeader = "AWSTraceHeader"
	systemAttributeStringType     = "String"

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

// wireMessageAttribute is the JSON shape of a single SQS MessageAttribute.
type wireMessageAttribute struct {
	DataType    string `json:"DataType"`
	StringValue string `json:"StringValue,omitempty"`
	BinaryValue []byte `json:"BinaryValue,omitempty"`
}

// validateSystemAttributes enforces the SQS contract that the only supported
// message system attribute is AWSTraceHeader (DataType String). It returns a
// human-readable reason when a request violates the contract, or "" when valid.
func validateSystemAttributes(attrs map[string]wireMessageAttribute) string {
	for name, v := range attrs {
		if name != systemAttributeAWSTraceHeader {
			return "Message system attribute name '" + name +
				"' is invalid. The only valid message system attribute is 'AWSTraceHeader'."
		}

		if v.DataType != "" && v.DataType != systemAttributeStringType {
			return "The message system attribute '" + name + "' must have data type 'String'."
		}
	}

	return ""
}

// toDriverMessageAttributes converts wire message attributes into driver form.
func toDriverMessageAttributes(in map[string]wireMessageAttribute) map[string]mqdriver.MessageAttributeValue {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]mqdriver.MessageAttributeValue, len(in))

	for k, v := range in {
		out[k] = mqdriver.MessageAttributeValue{
			DataType:    v.DataType,
			StringValue: v.StringValue,
			BinaryValue: v.BinaryValue,
		}
	}

	return out
}

// fromDriverMessageAttributes converts driver message attributes into wire form,
// filtering to the requested names (empty or "All"/".*" means all).
func fromDriverMessageAttributes(
	in map[string]mqdriver.MessageAttributeValue, names []string,
) map[string]wireMessageAttribute {
	if len(in) == 0 {
		return nil
	}

	want := attributeSelector(names)

	out := make(map[string]wireMessageAttribute, len(in))

	for k, v := range in {
		if !want(k) {
			continue
		}

		out[k] = wireMessageAttribute{
			DataType:    v.DataType,
			StringValue: v.StringValue,
			BinaryValue: v.BinaryValue,
		}
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// attributeSelector returns a predicate matching requested attribute names.
func attributeSelector(names []string) func(string) bool {
	if len(names) == 0 {
		return func(string) bool { return false }
	}

	set := make(map[string]bool, len(names))

	for _, n := range names {
		if n == attrAll || n == ".*" {
			return func(string) bool { return true }
		}

		set[n] = true
	}

	return func(k string) bool { return set[k] }
}
