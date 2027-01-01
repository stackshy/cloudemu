package driver

import "context"

// EventBridgeTagger is an OPTIONAL capability, discovered by type assertion:
// the tags of an AWS EventBridge rule or bus, by ARN.
type EventBridgeTagger interface {
	TagResource(ctx context.Context, arn string, tags map[string]string) error
	UntagResource(ctx context.Context, arn string, keys []string) error
	ListResourceTags(ctx context.Context, arn string) (map[string]string, error)
}
