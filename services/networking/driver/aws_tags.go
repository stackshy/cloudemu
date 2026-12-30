package driver

import "context"

// ResourceTagReader is an OPTIONAL capability, discovered by type assertion: it
// returns the tags of one AWS VPC resource, NotFound when it does not exist.
type ResourceTagReader interface {
	ResourceTags(ctx context.Context, id string) (map[string]string, error)
}
