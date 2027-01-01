package resourcegroups

import (
	"context"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/azure/tagsatscope"
	"github.com/stackshy/cloudemu/v2/services/resourcegroups/driver"
	subdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

var _ snapshot.Validator = (*Mock)(nil)

// ValidateRestored reports the resources whose resource group does not exist.
//
//cloudemu:nointercept restore validation
func (m *Mock) ValidateRestored(ctx context.Context) error {
	r := m.registry()
	if r == nil {
		return nil
	}

	return r.Validate(ctx)
}

// Named reports whether any subscription has a resource group called name.
func (m *Mock) Named(name string) bool {
	suffix := "/" + strings.ToLower(name)

	return m.store.Any(func(k string, _ map[string]any) bool { return strings.HasSuffix(k, suffix) })
}

var groupName = regexp.MustCompile(`^[\p{L}\p{N}_.()-]{1,90}$`)

// checkGroup refuses a name ARM does not accept and a body without a location of
// a region, and returns the location in its canonical spelling.
func checkGroup(name string, body map[string]any) (location string, err error) {
	if !groupName.MatchString(name) || strings.HasSuffix(name, ".") {
		return "", cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonInvalidName,
			"Resource group name '%s' is invalid. The name must be 1 to 90 characters of "+
				"alphanumerics, underscores, hyphens, periods and parentheses, and cannot end with a period.", name)
	}

	location, _ = body["location"].(string)
	if strings.TrimSpace(location) == "" {
		return "", cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonLocationRequired,
			"The location property is required for this definition.")
	}

	if !subdriver.IsRegion(location) {
		return "", cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonLocationNotAvailable,
			"The provided location '%s' is not available for resource group. "+
				"List of available regions can be found at the locations API.", location)
	}

	if raw, ok := body["tags"].(map[string]any); ok {
		tags := make(map[string]string, len(raw))
		for k, v := range raw {
			tags[k], _ = v.(string)
		}

		if err := tagsatscope.Validate(tags); err != nil {
			return "", err
		}
	}

	return subdriver.CanonicalLocation(location), nil
}
