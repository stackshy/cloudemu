package driver

import "context"

// ELBTagger is an OPTIONAL capability, discovered by type assertion: it changes
// the tags of an AWS ELBv2 resource, by ARN.
type ELBTagger interface {
	AddResourceTags(ctx context.Context, arn string, tags map[string]string) error
	RemoveResourceTags(ctx context.Context, arn string, keys []string) error
}
