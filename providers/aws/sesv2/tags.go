package sesv2

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/sesv2/driver"
)

// taggable is the common shape for a resource whose tags can be read and
// edited. Identities, configuration sets, and templates all satisfy it.
type taggable struct {
	// get returns the tags of the resource as resolved.
	get func() map[string]string
	// edit applies fn to the tags of a copy of the resource and stores it.
	edit func(fn func(tags *map[string]string) error) error
}

// resolveTaggable maps an SES ARN to the tag accessors for the referenced
// resource. Supported resources: identity, configuration-set, template.
func (m *Mock) resolveTaggable(arn string) (*taggable, error) {
	kind, name, ok := parseSESARN(arn)
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "%q is not a valid SES ARN", arn)
	}

	switch kind {
	case "identity":
		d, err := m.getIdentity(name)
		if err != nil {
			return nil, err
		}

		return &taggable{
			get: func() map[string]string { return d.id.Tags },
			edit: func(fn func(*map[string]string) error) error {
				return m.editIdentity(name, func(id *driver.Identity) error { return fn(&id.Tags) })
			},
		}, nil
	case "configuration-set":
		d, ok := m.configSets.Get(name)
		if !ok {
			return nil, errConfigSetNotFound(name)
		}

		return &taggable{
			get: func() map[string]string { return d.cs.Tags },
			edit: func(fn func(*map[string]string) error) error {
				return m.editConfigSet(name, func(cs *driver.ConfigurationSet) error { return fn(&cs.Tags) })
			},
		}, nil
	case "template":
		d, err := m.getTemplate(name)
		if err != nil {
			return nil, err
		}

		return &taggable{
			get: func() map[string]string { return d.tpl.Tags },
			edit: func(fn func(*map[string]string) error) error {
				return m.editTemplate(name, func(tpl *driver.Template) error { return fn(&tpl.Tags) })
			},
		}, nil
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported SES resource %q", kind)
	}
}

// parseSESARN extracts the resource kind and name from an SES ARN of the shape
// arn:aws:ses:<region>:<account>:<kind>/<name>.
func parseSESARN(arn string) (kind, name string, ok bool) {
	const parts = 6

	seg := strings.SplitN(arn, ":", parts)
	if len(seg) != parts || seg[0] != "arn" || seg[2] != "ses" {
		return "", "", false
	}

	res := seg[5]

	slash := strings.Index(res, "/")
	if slash < 0 {
		return "", "", false
	}

	return res[:slash], res[slash+1:], true
}

// TagResource adds tags to the resource named by arn.
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	t, err := m.resolveTaggable(arn)
	if err != nil {
		return err
	}

	return t.edit(func(cur *map[string]string) error {
		merged, err := mergeTags(*cur, tags)
		if err != nil {
			return err
		}

		*cur = merged

		return nil
	})
}

// UntagResource removes the given tag keys from the resource named by arn.
func (m *Mock) UntagResource(_ context.Context, arn string, tagKeys []string) error {
	t, err := m.resolveTaggable(arn)
	if err != nil {
		return err
	}

	return t.edit(func(cur *map[string]string) error {
		for _, k := range tagKeys {
			delete(*cur, k)
		}

		return nil
	})
}

// ListTagsForResource returns the tags on the resource named by arn.
func (m *Mock) ListTagsForResource(_ context.Context, arn string) (map[string]string, error) {
	t, err := m.resolveTaggable(arn)
	if err != nil {
		return nil, err
	}

	return copyTags(t.get()), nil
}
