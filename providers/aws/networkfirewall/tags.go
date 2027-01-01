package networkfirewall

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	nfdriver "github.com/stackshy/cloudemu/v2/services/networkfirewall/driver"
)

// TagResource adds tags to any taggable resource (firewall, policy, rule group,
// TLS inspection configuration, VPC endpoint association) by ARN. Tagging does
// not rotate the resource's update token.
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := validateARN("ResourceArn", arn); err != nil {
		return err
	}

	found, err := m.editTags(arn, func(t map[string]string) error {
		if len(t)+newKeys(t, tags) > maxTags {
			return invalid("at most %d tags are allowed", maxTags)
		}

		for k, v := range tags {
			t[k] = v
		}

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "resource %q not found", arn)
	}

	return err
}

// UntagResource removes tags from a resource by ARN.
func (m *Mock) UntagResource(_ context.Context, arn string, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := validateARN("ResourceArn", arn); err != nil {
		return err
	}

	found, err := m.editTags(arn, func(t map[string]string) error {
		for _, k := range keys {
			delete(t, k)
		}

		return nil
	})
	if !found {
		return cerrors.Newf(cerrors.NotFound, "resource %q not found", arn)
	}

	return err
}

// ListTagsForResource returns a copy of the tags on the resource with the given ARN.
func (m *Mock) ListTagsForResource(_ context.Context, arn string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := validateARN("ResourceArn", arn); err != nil {
		return nil, err
	}

	t, found := m.tagsOf(arn)
	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "resource %q not found", arn)
	}

	return copyTags(t), nil
}

// tagsOf returns the Tags map of the resource with the given ARN. It is
// shared and read-only.
func (m *Mock) tagsOf(arn string) (map[string]string, bool) {
	for _, f := range m.firewalls.All() {
		if f.ARN == arn {
			return f.Tags, true
		}
	}

	for _, p := range m.policies.All() {
		if p.ARN == arn {
			return p.Tags, true
		}
	}

	for _, rg := range m.ruleGroups.All() {
		if rg.ARN == arn {
			return rg.Tags, true
		}
	}

	for _, t := range m.tlsConfigs.All() {
		if t.ARN == arn {
			return t.Tags, true
		}
	}

	if a, ok := m.associations.Get(arn); ok {
		return a.Tags, true
	}

	return nil, false
}

// editTags runs edit on a clone of the Tags map (never nil) of the resource
// with the given ARN and stores the clone when edit returns nil. found is
// false when no taggable resource has that ARN.
func (m *Mock) editTags(arn string, edit func(map[string]string) error) (found bool, err error) {
	tagged := func(t *map[string]string) error {
		if *t == nil {
			*t = map[string]string{}
		}

		return edit(*t)
	}

	if k, ok := keyOf(m.firewalls, func(f *nfdriver.Firewall) bool { return f.ARN == arn }); ok {
		return m.firewalls.Mutate(k, func(p **nfdriver.Firewall) error { return tagged(&(*p).Tags) })
	}

	if k, ok := keyOf(m.policies, func(p *nfdriver.FirewallPolicy) bool { return p.ARN == arn }); ok {
		return m.policies.Mutate(k, func(p **nfdriver.FirewallPolicy) error { return tagged(&(*p).Tags) })
	}

	if k, ok := keyOf(m.ruleGroups, func(rg *nfdriver.RuleGroup) bool { return rg.ARN == arn }); ok {
		return m.ruleGroups.Mutate(k, func(p **nfdriver.RuleGroup) error { return tagged(&(*p).Tags) })
	}

	if k, ok := keyOf(m.tlsConfigs, func(t *nfdriver.TLSInspectionConfig) bool { return t.ARN == arn }); ok {
		return m.tlsConfigs.Mutate(k, func(p **nfdriver.TLSInspectionConfig) error { return tagged(&(*p).Tags) })
	}

	return m.associations.Mutate(arn, func(p **nfdriver.VPCEndpointAssociation) error { return tagged(&(*p).Tags) })
}

// keyOf returns the key of a stored value match accepts.
func keyOf[V any](s *memstore.Store[V], match func(V) bool) (string, bool) {
	for k, v := range s.All() {
		if match(v) {
			return k, true
		}
	}

	return "", false
}

// newKeys counts the keys of add that the resource does not have yet: re-tagging
// an existing key is an overwrite, not a new tag.
func newKeys(have, add map[string]string) int {
	n := 0

	for k := range add {
		if _, ok := have[k]; !ok {
			n++
		}
	}

	return n
}
