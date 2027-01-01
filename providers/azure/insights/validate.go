package insights

import (
	"fmt"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/insights/driver"
)

const (
	maxShortNameLen       = 12
	maxSeverity           = 4
	maxAutoscaleProfiles  = 20
	maxRulesPerProfile    = 10
	webTestFrequencyShort = 300
	webTestFrequencyMid   = 600
	webTestFrequencyLong  = 900
)

// Metric alert evaluation frequencies and window sizes Azure accepts
// (Metric Alerts - Create Or Update, 2018-03-01).
func metricAlertFrequencies() []string {
	return []string{"PT1M", "PT5M", "PT15M", "PT30M", "PT1H"}
}

func metricAlertWindows() []string {
	return append(metricAlertFrequencies(), "PT6H", "PT12H", "P1D")
}

// validate applies the per-type rules.
func validate(res *driver.Resource) error {
	switch res.Type {
	case driver.TypeActionGroups:
		return validateActionGroup(res.Properties)
	case driver.TypeMetricAlerts:
		return validateMetricAlert(res.Properties)
	case driver.TypeAutoscaleSettings:
		return validateAutoscale(res.Properties)
	case driver.TypeScheduledQueryRules:
		return validateScheduledQueryRule(res.Properties)
	case driver.TypeDataCollectionRules:
		return validateDataCollectionRule(res.Properties)
	case driver.TypeWebTests:
		return validateWebTest(res.Properties)
	case driver.TypeSolutions:
		return validateSolution(res)
	}

	return nil
}

func validateActionGroup(p map[string]any) error {
	short := str(p, "groupShortName")
	if short == "" {
		return badRequest("The action group short name (groupShortName) is required.")
	}

	if len(short) > maxShortNameLen {
		return badRequest("The action group short name '%s' is too long. It can have at most %d characters.", short, maxShortNameLen)
	}

	return nil
}

func validateMetricAlert(p map[string]any) error {
	if err := validateSeverity(p); err != nil {
		return err
	}

	freq, window := str(p, "evaluationFrequency"), str(p, "windowSize")

	if freq != "" && !oneOf(freq, metricAlertFrequencies()) {
		return badRequest("Evaluation frequency '%s' is not supported. Supported values: %s.",
			freq, strings.Join(metricAlertFrequencies(), ", "))
	}

	if window != "" && !oneOf(window, metricAlertWindows()) {
		return badRequest("Window size '%s' is not supported. Supported values: %s.",
			window, strings.Join(metricAlertWindows(), ", "))
	}

	if freq != "" && window != "" {
		f, _ := driver.ParseDuration(freq)
		w, _ := driver.ParseDuration(window)

		if w < f {
			return badRequest("Window size '%s' must be greater than or equal to the evaluation frequency '%s'.", window, freq)
		}
	}

	return nil
}

func validateSeverity(p map[string]any) error {
	v, ok := p["severity"]
	if !ok || v == nil {
		return nil
	}

	n, ok := number(v)
	if !ok || n < 0 || n > maxSeverity || n != float64(int(n)) {
		return badRequest("Severity '%v' is not valid. Severity must be an integer between 0 and %d.", v, maxSeverity)
	}

	return nil
}

func validateAutoscale(p map[string]any) error {
	profiles := list(p, "profiles")
	if len(profiles) == 0 {
		return badRequest("An autoscale setting must have at least one profile.")
	}

	if len(profiles) > maxAutoscaleProfiles {
		return badRequest("An autoscale setting can have at most %d profiles; %d were supplied.", maxAutoscaleProfiles, len(profiles))
	}

	for _, raw := range profiles {
		profile, _ := raw.(map[string]any)
		if err := validateAutoscaleProfile(profile); err != nil {
			return err
		}
	}

	return nil
}

func validateAutoscaleProfile(profile map[string]any) error {
	name := str(profile, "name")

	if rules := list(profile, "rules"); len(rules) > maxRulesPerProfile {
		return badRequest("Profile '%s' has %d rules; a profile can have at most %d.", name, len(rules), maxRulesPerProfile)
	}

	capacity := obj(profile, "capacity")
	minimum, minOK := number(capacity["minimum"])
	maximum, maxOK := number(capacity["maximum"])
	def, defOK := number(capacity["default"])

	if !minOK || !maxOK || !defOK {
		return badRequest("Profile '%s' must set capacity minimum, maximum and default.", name)
	}

	if minimum < 0 || minimum > maximum || def < minimum || def > maximum {
		return badRequest("Profile '%s' capacity is not valid: minimum (%v) <= default (%v) <= maximum (%v) is required.",
			name, capacity["minimum"], capacity["default"], capacity["maximum"])
	}

	return nil
}

func validateScheduledQueryRule(p map[string]any) error {
	if len(list(p, "scopes")) == 0 {
		return badRequest("The scheduled query rule must have at least one scope.")
	}

	if len(list(obj(p, "criteria"), "allOf")) == 0 {
		return badRequest("The scheduled query rule criteria must have at least one condition (criteria.allOf).")
	}

	if err := validateSeverity(p); err != nil {
		return err
	}

	return validateDurations(p, "evaluationFrequency", "windowSize", "muteActionsDuration", "overrideQueryTimeRange")
}

// validateDurations checks that each named property, when set, is an ISO 8601
// duration.
func validateDurations(p map[string]any, fields ...string) error {
	for _, f := range fields {
		if v := str(p, f); v != "" {
			if _, ok := driver.ParseDuration(v); !ok {
				return badRequest("The %s '%s' is not a valid ISO 8601 duration.", f, v)
			}
		}
	}

	return nil
}

func validateDataCollectionRule(p map[string]any) error {
	declared := destinationNames(obj(p, "destinations"))

	for _, raw := range list(p, "dataFlows") {
		flow, _ := raw.(map[string]any)

		if len(list(flow, "streams")) == 0 {
			return invalidPayload("Each data flow must name at least one stream.")
		}

		dests := list(flow, "destinations")
		if len(dests) == 0 {
			return invalidPayload("Each data flow must name at least one destination.")
		}

		for _, d := range dests {
			name, _ := d.(string)
			if _, ok := declared[strings.ToLower(name)]; !ok {
				return invalidPayload("Data flow destination '%s' is not defined in the destinations section.", name)
			}
		}
	}

	return nil
}

// destinationNames collects every destination name declared under
// properties.destinations, whose members are arrays (logAnalytics, eventHubs,
// storageBlobs, ...) or a single object (azureMonitorMetrics).
func destinationNames(dests map[string]any) map[string]struct{} {
	out := map[string]struct{}{}

	for _, v := range dests {
		switch t := v.(type) {
		case []any:
			for _, item := range t {
				if m, ok := item.(map[string]any); ok && str(m, "name") != "" {
					out[strings.ToLower(str(m, "name"))] = struct{}{}
				}
			}
		case map[string]any:
			if str(t, "name") != "" {
				out[strings.ToLower(str(t, "name"))] = struct{}{}
			}
		}
	}

	return out
}

func validateWebTest(p map[string]any) error {
	for _, field := range []string{"SyntheticMonitorId", "Name"} {
		if str(p, field) == "" {
			return badRequest("The web test property '%s' is required.", field)
		}
	}

	if len(list(p, "Locations")) == 0 {
		return badRequest("A web test must run from at least one location (Locations).")
	}

	if !oneOf(str(p, "Kind"), []string{"ping", "multistep", "standard"}) {
		return badRequest("Web test kind '%s' is not valid. Valid kinds: ping, multistep, standard.", str(p, "Kind"))
	}

	if v, ok := p["Frequency"]; ok && v != nil {
		f, _ := number(v)
		if f != webTestFrequencyShort && f != webTestFrequencyMid && f != webTestFrequencyLong {
			return badRequest("Web test frequency %v is not valid. Valid values: 300, 600, 900 seconds.", v)
		}
	}

	return nil
}

func validateSolution(res *driver.Resource) error {
	plan, _ := res.Extra["plan"].(map[string]any)
	if str(plan, "name") == "" || str(plan, "publisher") == "" || str(plan, "product") == "" {
		return cerrors.New(cerrors.InvalidArgument, "The solution plan must set name, publisher and product.")
	}

	if str(res.Properties, "workspaceResourceId") == "" {
		return cerrors.New(cerrors.InvalidArgument, "The solution properties.workspaceResourceId is required.")
	}

	return nil
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)

	return s
}

func list(m map[string]any, key string) []any {
	l, _ := m[key].([]any)

	return l
}

func obj(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)

	return o
}

// number reads a JSON number or a numeric string.
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(n, 64)

		return f, err == nil
	}

	return 0, false
}

func oneOf(v string, allowed []string) bool {
	for _, a := range allowed {
		if strings.EqualFold(v, a) {
			return true
		}
	}

	return false
}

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
	for _, res := range m.ofType(driver.TypeActionGroups) {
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
	for _, res := range m.ofType(driver.TypeMetricAlerts) {
		if contains(actionGroupIDs(res.Properties), id) {
			return fmt.Sprintf("metric alert %q", res.Name)
		}
	}

	for _, res := range m.ofType(driver.TypeActivityLogAlerts) {
		if contains(activityLogActionGroupIDs(res.Properties), id) {
			return fmt.Sprintf("activity log alert %q", res.Name)
		}
	}

	return ""
}
