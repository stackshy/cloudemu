package driver

import "context"

// UserTagger is an OPTIONAL capability, discovered by type assertion: the tags
// of an AWS user.
type UserTagger interface {
	TagUser(ctx context.Context, userName string, tags map[string]string) error
	UntagUser(ctx context.Context, userName string, keys []string) error
	ListUserTags(ctx context.Context, userName string) (map[string]string, error)
}

// GroupMemberLister is an OPTIONAL capability, discovered by type assertion: it
// lists the users in an AWS group.
type GroupMemberLister interface {
	ListGroupMembers(ctx context.Context, groupName string) ([]UserInfo, error)
}
