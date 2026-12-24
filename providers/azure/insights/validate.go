package insights

import (
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
func validate(res *Resource) error {
	switch res.Type {
	case TypeActionGroups:
		return validateActionGroup(res.Properties)
	case TypeMetricAlerts:
		return validateMetricAlert(res.Properties)
	case TypeAutoscaleSettings:
		return validateAutoscale(res.Properties)
	case TypeScheduledQueryRules:
		return validateScheduledQueryRule(res.Properties)
	case TypeDataCollectionRules:
		return validateDataCollectionRule(res.Properties)
	case TypeWebTests:
		return validateWebTest(res.Properties)
	case TypeSolutions:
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
		f, _ := ParseDuration(freq)
		w, _ := ParseDuration(window)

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
			if _, ok := ParseDuration(v); !ok {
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

func validateSolution(res *Resource) error {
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

// ParseDuration parses the ISO 8601 durations Azure Monitor uses
// (P1D, PT5M, PT1H30M, PT30S). It reports false for anything else.
func ParseDuration(s string) (time.Duration, bool) {
	s = strings.ToUpper(s)
	if !strings.HasPrefix(s, "P") || len(s) < 3 {
		return 0, false
	}

	datePart, timePart, _ := strings.Cut(s[1:], "T")

	total, ok := sumUnits(datePart, map[byte]time.Duration{'D': 24 * time.Hour, 'W': 7 * 24 * time.Hour})
	if !ok {
		return 0, false
	}

	t, ok := sumUnits(timePart, map[byte]time.Duration{'H': time.Hour, 'M': time.Minute, 'S': time.Second})
	if !ok {
		return 0, false
	}

	return total + t, total+t > 0
}

func sumUnits(s string, units map[byte]time.Duration) (time.Duration, bool) {
	var total time.Duration

	start := 0

	for i := 0; i < len(s); i++ {
		unit, isUnit := units[s[i]]
		if !isUnit {
			continue
		}

		n, err := strconv.Atoi(s[start:i])
		if err != nil || n < 0 {
			return 0, false
		}

		total += time.Duration(n) * unit
		start = i + 1
	}

	return total, start == len(s)
}
