// Package driver defines the contract for AWS Resource Explorer 2: the index,
// the views and the default view of one region, their tags, searches over the
// inventory of the emulator, and the setup of several regions at once.
//
// Resource Explorer is AWS-only, so Azure and GCP have no counterpart.
package driver

import "context"

// Reasons of the errors that differ from the answer their code has.
const (
	// ReasonARNLength is an ARN that is empty or longer than 1011 characters.
	ReasonARNLength = "ARNLength"
	// ReasonNoIndex is a search in a region where Resource Explorer is turned
	// off, because it has no index.
	ReasonNoIndex = "NoIndex"
	// ReasonNotAdministrator is a call only the management account of an
	// organization or its delegated administrator may make.
	ReasonNotAdministrator = "NotAdministrator"
)

// ResourceExplorer is Resource Explorer as seen from one region. The indexes of
// an account know each other: it has one AGGREGATOR index at most, and that one
// searches every region.
//
// An argument that breaks a constraint of the API reference is InvalidArgument.
//
//cloudemu:primary
type ResourceExplorer interface {
	Views
	Indexes
	Tags
	Searches
	Setups
	AccountServices
}

// Page selects one page of a list. A nil MaxResults asks for the default size
// of the operation, and an empty NextToken for the first page.
type Page struct {
	NextToken  string
	MaxResults *int32
}

// Tags manages the tags of views and indexes, named by ARN. An ARN of neither
// is NotFound.
type Tags interface {
	ListTagsForResource(ctx context.Context, arn string) (map[string]string, error)
	// TagResource adds tags, replacing the value of a key that exists.
	TagResource(ctx context.Context, arn string, tags map[string]string) error
	UntagResource(ctx context.Context, arn string, keys []string) error
}
