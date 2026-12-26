package insights

import (
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
)

// idProvider is the provider segment of the ids the alarm engine keys action
// groups by. ARM ids match in any casing.
const idProvider = "microsoft.insights"

func resourceID(res *driver.Resource) string {
	return idgen.AzureID(res.Subscription, res.ResourceGroup, idProvider, res.Type, res.Name)
}

func actionGroupID(ref driver.ResourceRef) string {
	return idgen.AzureID(ref.Subscription, ref.ResourceGroup, idProvider, driver.TypeActionGroups, ref.Name)
}

// checkActionGroups refuses a metric alert that names an action group that does
// not exist, the way Azure Monitor does, rather than failing at breach time.
func (m *Mock) checkActionGroups(ids []string) error {
	for _, id := range ids {
		if !isActionGroupID(id) {
			return cerrors.Newf(cerrors.InvalidArgument, "actionGroupId %q is not a valid action group resource id", id)
		}

		if !m.actionGroupExists(id) {
			return cerrors.Newf(cerrors.InvalidArgument, "action group %q not found", id)
		}
	}

	return nil
}

// isActionGroupID reports whether id has the shape
// /subscriptions/{sub}[/resourceGroups/{rg}]/providers/{ns}/actionGroups/{name}.
func isActionGroupID(id string) bool {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if parts[0] != "subscriptions" {
		return false
	}

	const pair = 2

	rest := parts[min(pair, len(parts)):]
	if len(rest) >= pair && strings.EqualFold(rest[0], "resourceGroups") {
		rest = rest[pair:]
	}

	const tail = 4 // providers, namespace, type, name

	return len(rest) >= tail && rest[0] == "providers" && strings.EqualFold(rest[2], driver.TypeActionGroups) && rest[3] != ""
}

func (m *Mock) actionGroupExists(id string) bool {
	for _, res := range m.ofType(driver.TypeActionGroups) { //nolint:gocritic // the store holds values
		if strings.EqualFold(resourceID(&res), id) {
			return true
		}
	}

	return false
}

// activityLogActionGroupIDs extracts properties.actions.actionGroups[].
// actionGroupId from an activityLogAlert definition: the nested shape real
// Microsoft.Insights/activityLogAlerts use to link action groups, distinct
// from a metricAlert's flat properties.actions[].actionGroupId.
func activityLogActionGroupIDs(props map[string]any) []string {
	actions, ok := props["actions"].(map[string]any)
	if !ok {
		return nil
	}

	groups, ok := actions["actionGroups"].([]any)
	if !ok {
		return nil
	}

	ids := make([]string, 0, len(groups))

	for _, g := range groups {
		item, ok := g.(map[string]any)
		if !ok {
			continue
		}

		if id := str(item, "actionGroupId"); id != "" {
			ids = append(ids, id)
		}
	}

	return ids
}

// actionGroupUser names the alert, in any resource group, that still references
// the action group id, or returns "" when none does.
func (m *Mock) actionGroupUser(id string) string {
	for _, res := range m.ofType(driver.TypeMetricAlerts) { //nolint:gocritic // the store holds values
		if contains(actionGroupIDs(res.Properties), id) {
			return fmt.Sprintf("metric alert %q", res.Name)
		}
	}

	for _, res := range m.ofType(driver.TypeActivityLogAlerts) { //nolint:gocritic // the store holds values
		if contains(activityLogActionGroupIDs(res.Properties), id) {
			return fmt.Sprintf("activity log alert %q", res.Name)
		}
	}

	return ""
}
