package wafv2

import (
	"context"
)

// tagTarget adapts a stored resource to a uniform tag surface: its current
// tags (shared, read-only) and an edit that changes the tags on a clone.
type tagTarget struct {
	tags map[string]string
	edit func(fn func(tags *map[string]string) error) error
}

// findTagTarget locates the resource identified by arn across every store and
// returns a handle for its tags. The second return is false when no resource
// has that ARN.
func (m *Mock) findTagTarget(arn string) (tagTarget, bool) {
	for _, wd := range m.webACLs.All() {
		if wd.acl.ARN == arn {
			return tagTarget{tags: wd.acl.Tags, edit: func(fn func(*map[string]string) error) error {
				return m.editWebACL(wd, func(cur *webACLData) error { return fn(&cur.acl.Tags) })
			}}, true
		}
	}

	for _, sd := range m.ipSets.All() {
		if sd.set.ARN == arn {
			return tagTarget{tags: sd.set.Tags, edit: func(fn func(*map[string]string) error) error {
				return m.editIPSet(sd, func(cur *ipSetData) error { return fn(&cur.set.Tags) })
			}}, true
		}
	}

	for _, gd := range m.ruleGrps.All() {
		if gd.grp.ARN == arn {
			return tagTarget{tags: gd.grp.Tags, edit: func(fn func(*map[string]string) error) error {
				return m.editRuleGroup(gd, func(cur *ruleGroupData) error { return fn(&cur.grp.Tags) })
			}}, true
		}
	}

	for _, rd := range m.regexes.All() {
		if rd.set.ARN == arn {
			return tagTarget{tags: rd.set.Tags, edit: func(fn func(*map[string]string) error) error {
				return m.editRegexSet(rd, func(cur *regexSetData) error { return fn(&cur.set.Tags) })
			}}, true
		}
	}

	return tagTarget{}, false
}

// TagResource adds or overwrites tags on a WAFv2 resource.
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	t, ok := m.findTagTarget(arn)
	if !ok {
		return nonexistent("resource %q not found", arn)
	}

	return t.edit(func(cur *map[string]string) error {
		if *cur == nil {
			*cur = map[string]string{}
		}

		if len(*cur)+len(tags) > maxTags {
			return invalidParameter("a resource may have at most %d tags", maxTags)
		}

		for k, v := range tags {
			(*cur)[k] = v
		}

		return nil
	})
}

// UntagResource removes tags by key from a WAFv2 resource.
func (m *Mock) UntagResource(_ context.Context, arn string, tagKeys []string) error {
	t, ok := m.findTagTarget(arn)
	if !ok {
		return nonexistent("resource %q not found", arn)
	}

	return t.edit(func(cur *map[string]string) error {
		for _, k := range tagKeys {
			delete(*cur, k)
		}

		return nil
	})
}

// ListTagsForResource returns a copy of a WAFv2 resource's tags.
func (m *Mock) ListTagsForResource(
	_ context.Context, arn string,
) (resourceARN string, tags map[string]string, err error) {
	t, ok := m.findTagTarget(arn)
	if !ok {
		return "", nil, nonexistent("resource %q not found", arn)
	}

	return arn, copyTags(t.tags), nil
}
