package monitoring

import (
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	maxGoal          = 0.9999
	day              = 24 * time.Hour
	maxRollingPeriod = 30 * day
)

func (m *Mock) prepareGroupLocked(parent string, doc map[string]any) error {
	if str(doc, fieldDisplayName) == "" {
		return invalidField("group.display_name", "a display name is required.")
	}

	if str(doc, fieldFilter) == "" {
		return invalidField("group.filter", "a filter is required.")
	}

	p := str(doc, "parentName")
	if p == "" {
		return nil
	}

	r, ok := m.lookupLocked(driver.GCPGroups, p)
	if !ok || r.Parent != parent {
		return notFound("Group", p)
	}

	if p == str(doc, fieldName) {
		return invalidField("group.parent_name", "a group cannot be its own parent.")
	}

	return nil
}

// deleteChildGroupsLocked removes a group's descendants when recursive, and
// refuses the delete otherwise.
func (m *Mock) deleteChildGroupsLocked(name string, recursive bool) error {
	var children []string

	for n, r := range m.resources.All() {
		if r.Kind == driver.GCPGroups && str(r.Doc, "parentName") == name {
			children = append(children, n)
		}
	}

	if len(children) > 0 && !recursive {
		return cerrors.Newf(cerrors.FailedPrecondition, "Group %s has child groups and cannot be deleted.", name)
	}

	for _, c := range children {
		if err := m.deleteChildGroupsLocked(c, recursive); err != nil {
			return err
		}

		m.resources.Delete(c)
	}

	return nil
}

func prepareService(doc map[string]any) error {
	kinds := []string{"custom", "appEngine", "cloudEndpoints", "clusterIstio", "meshIstio", "istioCanonicalService",
		"cloudRun", "gkeNamespace", "gkeWorkload", "gkeService", "basicService"}

	if !slices.ContainsFunc(kinds, func(k string) bool { return obj(doc, k) != nil }) {
		return invalidField("service", "a service type such as custom or basic_service must be set.")
	}

	return nil
}

func prepareObjective(doc map[string]any) error {
	const field = "service_level_objective"

	goal, ok := num(doc, "goal")
	if !ok || goal <= 0 || goal > maxGoal {
		return invalidField(field+".goal", "must be greater than 0 and at most 0.9999.")
	}

	if countSet(obj(doc, "serviceLevelIndicator"), "basicSli", "requestBased", "windowsBased") != 1 {
		return invalidField(field+".service_level_indicator", "exactly one indicator type must be set.")
	}

	return checkPeriod(field, str(doc, "rollingPeriod"), str(doc, "calendarPeriod"))
}

func checkPeriod(field, rolling, calendar string) error {
	if (rolling == "") == (calendar == "") {
		return invalidField(field, "exactly one of rolling_period or calendar_period must be set.")
	}

	if calendar != "" {
		if !slices.Contains([]string{"DAY", "WEEK", "FORTNIGHT", "MONTH"}, calendar) {
			return invalidField(field+".calendar_period", "unsupported period %q.", calendar)
		}

		return nil
	}

	d, err := parseDuration(rolling)
	if err != nil || d < day || d > maxRollingPeriod || d%day != 0 {
		return invalidField(field+".rolling_period", "must be a whole number of days, at most 30.")
	}

	return nil
}
