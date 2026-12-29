package driver

import "context"

// TagLimiter is an OPTIONAL capability, discovered by type assertion: the tag
// restrictions of AWS EC2, which hold for every resource that CreateTags takes. CreateTags checks all
// resources before it tags one. The calls that tag a resource check it again.
type TagLimiter interface {
	// CheckUserTags checks the tags of one request.
	CheckUserTags(ctx context.Context, tags map[string]string) error
	// CheckTagCount refuses tags that would give a resource holding existing
	// more tags than it may have.
	CheckTagCount(ctx context.Context, existing, tags map[string]string) error
}
