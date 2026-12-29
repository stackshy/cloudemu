// Package driver defines the contract for AWS Resource Explorer: the views,
// the index and the default view of one region, and their tags.
//
// Resource Explorer is AWS-only, so Azure and GCP have no counterpart.
// Searches are not part of it: the wire handler runs them on the resource
// discovery engine.
package driver

import "context"

// ReasonARNLength is the reason of the error for an ARN that is empty or longer
// than 1011 characters.
const ReasonARNLength = "ARNLength"

// ResourceExplorer is the Resource Explorer state of one region.
//
//cloudemu:primary
type ResourceExplorer interface {
	Views
	Indexes
	Tags
}

// Tags manages the tags of views and indexes, named by ARN. An ARN of neither
// is NotFound.
type Tags interface {
	ListTagsForResource(ctx context.Context, arn string) (map[string]string, error)
	// TagResource adds tags, replacing the value of a key that exists.
	TagResource(ctx context.Context, arn string, tags map[string]string) error
	UntagResource(ctx context.Context, arn string, keys []string) error
}
