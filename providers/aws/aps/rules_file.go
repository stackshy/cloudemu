package aps

import "time"

// Limits on a rules file.
const (
	// maxNamespaceGroupNameBytes caps the combined length of a namespace name
	// and any of its group names.
	maxNamespaceGroupNameBytes = 721

	// minRuleInterval is the default quota on how often a group may evaluate.
	minRuleInterval = 30 * time.Second
)

// rulesFile is a Prometheus rules file.
type rulesFile struct {
	Groups []ruleGroup `yaml:"groups"`
}

type ruleGroup struct {
	Name        string            `yaml:"name"`
	Interval    string            `yaml:"interval"`
	QueryOffset string            `yaml:"query_offset"`
	Limit       int               `yaml:"limit"`
	Labels      map[string]string `yaml:"labels"`
	Rules       []rule            `yaml:"rules"`
}

type rule struct {
	Record        string            `yaml:"record"`
	Alert         string            `yaml:"alert"`
	Expr          string            `yaml:"expr"`
	For           string            `yaml:"for"`
	KeepFiringFor string            `yaml:"keep_firing_for"`
	Labels        map[string]string `yaml:"labels"`
	Annotations   map[string]string `yaml:"annotations"`
}

func malformedRules(format string, args ...any) error {
	return validation("data", "Malformed rule group namespace: "+format, args...)
}

// checkRulesFile validates the base64 rules file of a namespace the way
// Prometheus loads one, and returns how many rules it holds. PromQL expressions
// are only checked for presence: the emulator has no PromQL parser.
func checkRulesFile(namespace, data string) (int, error) {
	raw, err := decodeDefinition("data", data)
	if err != nil {
		return 0, err
	}

	var file rulesFile
	if err := decodeStrictYAML(raw, &file); err != nil {
		return 0, malformedRules("%v", err)
	}

	count := 0
	seen := map[string]bool{}

	for i := range file.Groups {
		g := &file.Groups[i]

		if seen[g.Name] {
			return 0, malformedRules("groupname %q is repeated in the same file", g.Name)
		}

		seen[g.Name] = true

		if err := g.check(namespace); err != nil {
			return 0, err
		}

		count += len(g.Rules)
	}

	return count, nil
}

func (g *ruleGroup) check(namespace string) error {
	if g.Name == "" {
		return malformedRules("groupname must not be empty")
	}

	if len(namespace)+len(g.Name) > maxNamespaceGroupNameBytes {
		return malformedRules("the combined length of the namespace and group name must not exceed %d bytes", maxNamespaceGroupNameBytes)
	}

	if err := g.checkTiming(); err != nil {
		return err
	}

	if err := checkRuleLabels(g.Name, g.Labels); err != nil {
		return err
	}

	for i := range g.Rules {
		if err := g.Rules[i].check(g.Name); err != nil {
			return err
		}
	}

	return nil
}

func (g *ruleGroup) checkTiming() error {
	if g.QueryOffset != "" {
		if _, ok := parsePromDuration(g.QueryOffset); !ok {
			return malformedRules("group %q: not a valid duration string: %q", g.Name, g.QueryOffset)
		}
	}

	if g.Interval == "" {
		return nil
	}

	interval, ok := parsePromDuration(g.Interval)
	if !ok {
		return malformedRules("group %q: not a valid duration string: %q", g.Name, g.Interval)
	}

	// Prometheus reads an interval of 0 as unset.
	if interval != 0 && interval < minRuleInterval {
		return quotaExceeded(kindRuleGroupsNamespace, g.Name, quotaRuleInterval,
			"The evaluation interval of rule group %q must be at least %s.", g.Name, minRuleInterval)
	}

	return nil
}

func (r *rule) check(group string) error {
	switch {
	case r.Record != "" && r.Alert != "":
		return malformedRules("group %q: only one of 'record' and 'alert' must be set", group)
	case r.Record == "" && r.Alert == "":
		return malformedRules("group %q: one of 'record' or 'alert' must be set", group)
	case r.Expr == "":
		return malformedRules("group %q, rule %q: field 'expr' must be set in rule", group, r.Record+r.Alert)
	case r.Record != "":
		if err := r.checkRecording(group); err != nil {
			return err
		}
	default:
		if err := r.checkAlerting(group); err != nil {
			return err
		}
	}

	return checkRuleLabels(group, r.Labels)
}

func (r *rule) checkRecording(group string) error {
	switch {
	case r.For != "" || r.KeepFiringFor != "":
		return malformedRules("group %q, rule %q: 'for' and 'keep_firing_for' are invalid in a recording rule", group, r.Record)
	case len(r.Annotations) > 0:
		return malformedRules("group %q, rule %q: invalid field 'annotations' in recording rule", group, r.Record)
	case !metricNamePattern.MatchString(r.Record):
		return malformedRules("group %q: invalid recording rule name: %q", group, r.Record)
	default:
		return nil
	}
}

func (r *rule) checkAlerting(group string) error {
	for _, d := range []string{r.For, r.KeepFiringFor} {
		if d == "" {
			continue
		}

		if _, ok := parsePromDuration(d); !ok {
			return malformedRules("group %q, rule %q: not a valid duration string: %q", group, r.Alert, d)
		}
	}

	for name := range r.Annotations {
		if !isLabelName(name) {
			return malformedRules("group %q, rule %q: invalid annotation name: %q", group, r.Alert, name)
		}
	}

	return nil
}

func checkRuleLabels(group string, labels map[string]string) error {
	for name := range labels {
		if !isLabelName(name) || name == metricNameLabel {
			return malformedRules("group %q: invalid label name: %q", group, name)
		}
	}

	return nil
}
