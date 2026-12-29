package ec2

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// tagsOf returns the stored tags of a non-instance EC2 resource ID (by
// prefix). Returns false when the ID is unknown or the resource does not
// exist. The map is shared: callers only read it.
func (m *Mock) tagsOf(id string) (map[string]string, bool) {
	switch {
	case strings.HasPrefix(id, "vol-"):
		if d, ok := m.volumes.Get(id); ok {
			return d.Tags, true
		}
	case strings.HasPrefix(id, "snap-"):
		if d, ok := m.snapshots.Get(id); ok {
			return d.Tags, true
		}
	case strings.HasPrefix(id, "ami-"):
		if d, ok := m.images.Get(id); ok {
			return d.Tags, true
		}
	case strings.HasPrefix(id, "i-"):
		if d, ok := m.instances.Get(id); ok {
			return d.Tags, true
		}
	case strings.HasPrefix(id, "lt-"):
		if d, err := m.resolveTemplate("", id); err == nil {
			return d.Tags, true
		}
	}

	return nil, false
}

// editTags runs fn against the tags of a copy of the instance, volume,
// snapshot, image or launch template id and stores the copy. Returns false when the resource
// does not exist.
func (m *Mock) editTags(id string, fn func(map[string]string)) bool {
	var found bool

	switch {
	case strings.HasPrefix(id, "i-"):
		found, _ = m.instances.Mutate(id, func(p **instanceData) error { (*p).Tags = withTags((*p).Tags, fn); return nil })
	case strings.HasPrefix(id, "vol-"):
		found, _ = m.volumes.Mutate(id, func(p **driver.VolumeInfo) error { (*p).Tags = withTags((*p).Tags, fn); return nil })
	case strings.HasPrefix(id, "snap-"):
		found, _ = m.snapshots.Mutate(id, func(p **driver.SnapshotInfo) error { (*p).Tags = withTags((*p).Tags, fn); return nil })
	case strings.HasPrefix(id, "ami-"):
		found, _ = m.images.Mutate(id, func(p **driver.ImageInfo) error { (*p).Tags = withTags((*p).Tags, fn); return nil })
	case strings.HasPrefix(id, "lt-"):
		tmpl, err := m.resolveTemplate("", id)
		if err != nil {
			return false
		}

		found, _ = m.templates.Mutate(tmpl.Name, func(p **driver.LaunchTemplate) error { (*p).Tags = withTags((*p).Tags, fn); return nil })
	}

	return found
}

// withTags runs fn on tags, created when nil, and returns them.
func withTags(tags map[string]string, fn func(map[string]string)) map[string]string {
	if tags == nil {
		tags = map[string]string{}
	}

	fn(tags)

	return tags
}

// TagResource applies tags to an EC2 instance, volume, snapshot, or image by
// ID. This backs the EC2 CreateTags API for compute resources (VPC-family IDs
// are handled by the networking provider). Returns NotFound for an unknown ID.
func (m *Mock) TagResource(_ context.Context, id string, tags map[string]string) error {
	apply := func(dst map[string]string) {
		for k, v := range tags {
			dst[k] = v
		}
	}

	if !m.editTags(id, apply) {
		return cerrors.Newf(cerrors.NotFound, "resource %q not found", id)
	}

	return nil
}

// UntagResource removes tags by key from an EC2 resource. An empty key list
// clears all tags, matching EC2 DeleteTags semantics.
func (m *Mock) UntagResource(_ context.Context, id string, keys []string) error {
	remove := func(dst map[string]string) {
		if len(keys) == 0 {
			for k := range dst {
				delete(dst, k)
			}

			return
		}

		for _, k := range keys {
			delete(dst, k)
		}
	}

	if !m.editTags(id, remove) {
		return cerrors.Newf(cerrors.NotFound, "resource %q not found", id)
	}

	return nil
}

// ResourceTags returns a copy of the current tags on an EC2 instance, volume,
// snapshot, or image, or NotFound for an unknown ID. The EC2 CreateTags and
// DeleteTags handler reads it for every resource in a batch before writing, so
// an unknown id, a tag-limit breach, or a DeleteTags value mismatch is decided
// before any resource changes.
func (m *Mock) ResourceTags(_ context.Context, id string) (map[string]string, error) {
	src, ok := m.tagsOf(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "resource %q not found", id)
	}

	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}

	return out, nil
}

// The tag restrictions of EC2. Lengths count Unicode characters. Tags in the
// reserved namespace are AWS-generated and do not count toward the limit.
const (
	maxUserTagsPerResource = 50
	maxTagKeyLen           = 128
	maxTagValueLen         = 256
	reservedTagPrefix      = "aws:"
)

var _ driver.TagLimiter = (*Mock)(nil)

func errTagLimit() error {
	return cerrors.NewReason(cerrors.ResourceExhausted, "TagLimitExceeded", "The maximum number of tags per resource is 50")
}

// CheckUserTags implements driver.TagLimiter. A value may start with "aws:".
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckUserTags(_ context.Context, tags map[string]string) error {
	if len(tags) > maxUserTagsPerResource {
		return errTagLimit()
	}

	for k, v := range tags {
		if strings.HasPrefix(k, reservedTagPrefix) {
			return cerrors.NewReason(cerrors.InvalidArgument, "InvalidTagKey.Malformed",
				"The specified tag key is not valid. Tag keys cannot be empty or null, and cannot start with aws:")
		}

		if utf8.RuneCountInString(k) > maxTagKeyLen {
			return cerrors.New(cerrors.InvalidArgument, fmt.Sprintf("Tag key exceeds the maximum length of %d characters", maxTagKeyLen))
		}

		if utf8.RuneCountInString(v) > maxTagValueLen {
			return cerrors.New(cerrors.InvalidArgument, fmt.Sprintf("Tag value exceeds the maximum length of %d characters", maxTagValueLen))
		}
	}

	return nil
}

// CheckTagCount implements driver.TagLimiter. A key existing already has is
// overwritten, not added.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckTagCount(_ context.Context, existing, tags map[string]string) error {
	n := len(tags)

	for k := range existing {
		if _, overwritten := tags[k]; !overwritten && !strings.HasPrefix(k, reservedTagPrefix) {
			n++
		}
	}

	if n > maxUserTagsPerResource {
		return errTagLimit()
	}

	return nil
}
