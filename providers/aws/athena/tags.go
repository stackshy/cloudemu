package athena

import (
	"context"
	"strings"
)

// TagResource merges tags onto a resource, keyed by the caller-supplied ARN.
func (m *Mock) TagResource(_ context.Context, resourceARN string, tags map[string]string) error {
	if resourceARN == "" {
		return invalidRequest("ResourceARN is required")
	}

	if err := m.requireTaggable(resourceARN); err != nil {
		return err
	}

	m.storeTags(resourceARN, tags)

	return nil
}

// UntagResource removes the named tag keys from a resource.
func (m *Mock) UntagResource(_ context.Context, resourceARN string, tagKeys []string) error {
	if resourceARN == "" {
		return invalidRequest("ResourceARN is required")
	}

	if err := m.requireTaggable(resourceARN); err != nil {
		return err
	}

	m.tagsMu.Lock()
	defer m.tagsMu.Unlock()

	existing := m.tags[resourceARN]
	if existing == nil {
		return nil
	}

	for _, k := range tagKeys {
		delete(existing, k)
	}

	if len(existing) == 0 {
		delete(m.tags, resourceARN)
	}

	return nil
}

// ListTagsForResource returns a resource's tags (empty when none are set). A
// workgroup or data catalog ARN that does not exist is an InvalidRequestException.
func (m *Mock) ListTagsForResource(_ context.Context, resourceARN string) (map[string]string, error) {
	if resourceARN == "" {
		return nil, invalidRequest("ResourceARN is required")
	}

	if err := m.requireTaggable(resourceARN); err != nil {
		return nil, err
	}

	m.tagsMu.RLock()
	defer m.tagsMu.RUnlock()

	return copyStringMap(m.tags[resourceARN]), nil
}

// requireTaggable rejects a workgroup or data catalog ARN whose resource does
// not exist, as real Athena does. ARNs of other shapes pass through.
func (m *Mock) requireTaggable(resourceARN string) error {
	idx := strings.LastIndex(resourceARN, ":")
	if idx < 0 {
		return nil
	}

	kind, name, ok := strings.Cut(resourceARN[idx+1:], "/")
	if !ok {
		return nil
	}

	switch kind {
	case "workgroup":
		if _, found := m.workGroups.Get(name); !found {
			return invalidRequest("WorkGroup %s is not found", name)
		}
	case "datacatalog":
		if _, found := m.dataCatalogs.Get(name); !found {
			return invalidRequest("Data catalog %s was not found", name)
		}
	}

	return nil
}

// storeTags merges tags under an ARN, allocating the inner map on first use.
func (m *Mock) storeTags(resourceARN string, tags map[string]string) {
	if len(tags) == 0 {
		return
	}

	m.tagsMu.Lock()
	defer m.tagsMu.Unlock()

	existing := m.tags[resourceARN]
	if existing == nil {
		existing = map[string]string{}
		m.tags[resourceARN] = existing
	}

	for k, v := range tags {
		existing[k] = v
	}
}

// deleteTags drops all tags recorded for an ARN.
func (m *Mock) deleteTags(resourceARN string) {
	m.tagsMu.Lock()
	defer m.tagsMu.Unlock()

	delete(m.tags, resourceARN)
}
