package driver

import "context"

// ResourceTagger is an OPTIONAL capability, discovered by type assertion: the
// tags of an EKS resource, by ARN.
type ResourceTagger interface {
	TagResource(ctx context.Context, arn string, tags map[string]string) error
	UntagResource(ctx context.Context, arn string, keys []string) error
	ListResourceTags(ctx context.Context, arn string) (map[string]string, error)
}
