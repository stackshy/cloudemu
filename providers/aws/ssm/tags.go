package ssm

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
)

var _ ssmdriver.ParameterTags = (*Mock)(nil)

// TagParameter adds or overwrites tags on a parameter (SSM AddTagsToResource
// with ResourceType=Parameter).
func (m *Mock) TagParameter(_ context.Context, name string, tags map[string]string) error {
	pd, ok := m.params.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "parameter %q not found", name)
	}

	return m.editParam(pd, func(cur *paramData) error {
		if cur.tags == nil {
			cur.tags = make(map[string]string, len(tags))
		}

		for k, v := range tags {
			cur.tags[k] = v
		}

		return nil
	})
}

// UntagParameter removes tags by key from a parameter (SSM
// RemoveTagsFromResource).
func (m *Mock) UntagParameter(_ context.Context, name string, keys []string) error {
	pd, ok := m.params.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "parameter %q not found", name)
	}

	return m.editParam(pd, func(cur *paramData) error {
		for _, k := range keys {
			delete(cur.tags, k)
		}

		return nil
	})
}

// copyTags returns a defensive copy of the given tag map, or nil when empty.
func copyTags(tags map[string]string) map[string]string {
	if len(tags) == 0 {
		return nil
	}

	out := make(map[string]string, len(tags))
	for k, v := range tags {
		out[k] = v
	}

	return out
}

// ListParameterTags returns a parameter's tags (SSM ListTagsForResource).
func (m *Mock) ListParameterTags(_ context.Context, name string) (map[string]string, error) {
	pd, ok := m.params.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "parameter %q not found", name)
	}

	out := make(map[string]string, len(pd.tags))
	for k, v := range pd.tags {
		out[k] = v
	}

	return out, nil
}

// CheckTagResourceType refuses a resource type SSM can't tag. The emulator holds
// none of the types other than parameters and documents, so every id of them is
// unknown.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) CheckTagResourceType(_ context.Context, resourceType string) error {
	switch resourceType {
	case "Parameter", "Document":
		return nil
	case kindManagedInstance, "MaintenanceWindow", "PatchBaseline", "OpsItem", "OpsMetadata", kindAutomation, "Association":
		return ssmErrf(excInvalidResourceID, errors.NotFound,
			"The resource ID isn't valid. Verify that you entered the correct ID and try again.")
	default:
		return ssmErrf(excInvalidResourceType, errors.InvalidArgument,
			"The resource type isn't valid. For example, if you are attempting to tag an EC2 instance, "+
				"the instance must be a registered managed node.")
	}
}
