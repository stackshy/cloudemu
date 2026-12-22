package dynamodb

import (
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// fromWireItem converts a DynamoDB wire-format item to a plain map. The
// canonical decoder lives in the driver package (dbdriver.UnmarshalItem) so the
// Step Functions DynamoDB integration decodes identically.
func fromWireItem(wire map[string]any) map[string]any {
	return dbdriver.UnmarshalItem(wire)
}

// toWireItem converts a plain map back to DynamoDB wire format. It delegates to
// the canonical driver-package encoder so the control-plane responses, the
// Streams data plane, and Lambda stream event delivery all render identical
// AttributeValue JSON.
func toWireItem(item map[string]any) map[string]any {
	return dbdriver.MarshalItem(item)
}
