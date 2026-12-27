package monitoring

import (
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	fieldParentName = "parentName"

	selectChildren    = "childrenOfGroup"
	selectAncestors   = "ancestorsOfGroup"
	selectDescendants = "descendantsOfGroup"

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

	return m.checkGroupParentLocked(parent, str(doc, fieldName), str(doc, fieldParentName))
}

// checkGroupParentLocked requires the parent to exist in the project and not to
// be the group itself or one of its descendants.
func (m *Mock) checkGroupParentLocked(project, name, parentName string) error {
	if parentName == "" {
		return nil
	}

	if r, ok := m.lookupLocked(driver.GCPGroups, parentName); !ok || r.Parent != project {
		return notFound("Group", parentName)
	}

	if name != "" && (parentName == name || slices.Contains(m.ancestorsLocked(parentName), name)) {
		return invalidField("group.parent_name", "a group cannot be its own ancestor.")
	}

	return nil
}

// ancestorsLocked walks a group's parents, nearest first. The visited set ends
// the walk on a cycle restored from an older snapshot.
func (m *Mock) ancestorsLocked(name string) []string {
	var out []string

	visited := map[string]bool{name: true}

	for {
		r, ok := m.lookupLocked(driver.GCPGroups, name)
		if !ok {
			return out
		}

		name = str(r.Doc, fieldParentName)
		if name == "" || visited[name] {
			return out
		}

		visited[name] = true

		out = append(out, name)
	}
}

// childrenLocked indexes the groups by parent name.
func (m *Mock) childrenLocked() map[string][]string {
	out := map[string][]string{}

	for n, r := range m.resources.All() {
		if p := str(r.Doc, fieldParentName); r.Kind == driver.GCPGroups && p != "" {
			out[p] = append(out[p], n)
		}
	}

	return out
}

// descendantsLocked returns every group below name.
func (m *Mock) descendantsLocked(name string) []string {
	children := m.childrenLocked()
	visited := map[string]bool{name: true}

	var out []string

	for queue := []string{name}; len(queue) > 0; queue = queue[1:] {
		for _, c := range children[queue[0]] {
			if !visited[c] {
				visited[c] = true

				out = append(out, c)
				queue = append(queue, c)
			}
		}
	}

	return out
}

// deleteChildGroupsLocked removes a group's descendants when recursive, and
// refuses the delete otherwise.
func (m *Mock) deleteChildGroupsLocked(name string, recursive bool) error {
	below := m.descendantsLocked(name)
	if len(below) > 0 && !recursive {
		return cerrors.Newf(cerrors.FailedPrecondition, "Group %s has child groups and cannot be deleted.", name)
	}

	for _, c := range below {
		m.resources.Delete(c)
	}

	return nil
}

// listGroupsLocked applies the childrenOfGroup, ancestorsOfGroup and
// descendantsOfGroup selectors of groups.list, and returns the rest of the
// filter.
func (m *Mock) listGroupsLocked(parent string, filter *filterExpr) ([]map[string]any, *filterExpr, error) {
	docs := m.listLocked(driver.GCPGroups, parent)

	rest := &filterExpr{}

	for _, term := range filter.terms {
		if term.clause == nil {
			rest.terms = append(rest.terms, term)

			continue
		}

		var keep []string

		of := term.clause.values[0]

		switch term.clause.key {
		case selectChildren:
			keep = m.childrenLocked()[of]
		case selectAncestors:
			keep = m.ancestorsLocked(of)
		case selectDescendants:
			keep = m.descendantsLocked(of)
		default:
			rest.terms = append(rest.terms, term)

			continue
		}

		if _, ok := m.lookupLocked(driver.GCPGroups, of); !ok {
			return nil, nil, notFound("Group", of)
		}

		docs = slices.DeleteFunc(docs, func(d map[string]any) bool { return !slices.Contains(keep, str(d, fieldName)) })
	}

	return docs, rest, nil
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

	indicator := obj(doc, "serviceLevelIndicator")
	if countSet(indicator, "basicSli", "requestBased", "windowsBased") != 1 {
		return invalidField(field+".service_level_indicator", "exactly one indicator type must be set.")
	}

	if err := checkDuration(field+".service_level_indicator.windows_based.window_period",
		str(obj(indicator, "windowsBased"), "windowPeriod")); err != nil {
		return err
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

	d, err := parseDuration(field+".rolling_period", rolling)
	if err != nil {
		return err
	}

	if d < day || d > maxRollingPeriod || d%day != 0 {
		return invalidField(field+".rolling_period", "must be a whole number of days, at most 30.")
	}

	return nil
}
