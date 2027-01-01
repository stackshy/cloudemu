package aps

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// maxRulesPerWorkspace is the default quota of rules across all of a
// workspace's rule-groups namespaces.
const maxRulesPerWorkspace = 2000

func (m *Mock) viewNamespace(ns *driver.RuleGroupsNamespace) *driver.RuleGroupsNamespace {
	out := *ns
	out.Tags = maps.Clone(ns.Tags)
	out.Status = m.observe(ns.Status, ns.Updated, ns.ModifiedAt)

	return &out
}

// checkRulesQuota checks that the workspace's rules, with namespace name holding
// count of them, fit the rules-per-workspace quota.
func checkRulesQuota(w *driver.Workspace, name string, count int) error {
	total := count

	for k := range w.RuleGroups {
		if k != name {
			total += w.RuleGroups[k].RuleCount
		}
	}

	if total > maxRulesPerWorkspace {
		return quotaExceeded(kindWorkspace, w.WorkspaceID, quotaRules,
			"Limit exceeded. Maximum of %d rules per workspace.", maxRulesPerWorkspace)
	}

	return nil
}

// CreateRuleGroupsNamespace creates a rule-groups namespace under a workspace,
// directly in the ACTIVE state. The rules file is validated and then stored
// verbatim. A repeated ClientToken within the dedup window returns the live
// namespace already created for it instead of hitting the name-conflict check. A
// retried create resends the same Name and would otherwise conflict with itself.
// The token is scoped to the workspace+name it was sent for and only replays
// while that namespace still exists. A name already in use under a different (or
// no) token yields a ConflictException.
func (m *Mock) CreateRuleGroupsNamespace(
	ctx context.Context, in *driver.RuleGroupsNamespaceInput,
) (*driver.RuleGroupsNamespace, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if err := checkNamespaceName(in.Name); err != nil {
		return nil, err
	}

	if err := checkTags(in.Tags); err != nil {
		return nil, err
	}

	now := m.now()

	return idempotency.Do(ctx, m.rgTokens, idempotency.Scoped(in.ClientToken, in.WorkspaceID, in.Name), now,
		func(ctx context.Context, instance string) (*driver.RuleGroupsNamespace, error) {
			ns, err := m.DescribeRuleGroupsNamespace(ctx, in.WorkspaceID, in.Name)
			if err == nil && ns.InstanceID != instance {
				return nil, namespaceNotFound(in.WorkspaceID, in.Name)
			}

			return ns, err
		},
		func() (*driver.RuleGroupsNamespace, error) { return m.setNamespace(in, now, false) },
		func(ns *driver.RuleGroupsNamespace) string { return ns.InstanceID })
}

// PutRuleGroupsNamespace creates or replaces a rule-groups namespace. On replace
// the arn, createdAt and tags are preserved and the definition blob and
// modifiedAt are updated.
func (m *Mock) PutRuleGroupsNamespace(
	ctx context.Context, in *driver.RuleGroupsNamespaceInput,
) (*driver.RuleGroupsNamespace, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if err := checkNamespaceName(in.Name); err != nil {
		return nil, err
	}

	if in.ClientToken != "" {
		ctx = driver.WithClientToken(ctx, in.ClientToken)
	}

	return updateOnce(ctx, m, []string{"put-namespace", in.WorkspaceID, in.Name},
		func() (*driver.RuleGroupsNamespace, error) {
			return m.DescribeRuleGroupsNamespace(ctx, in.WorkspaceID, in.Name)
		},
		func() (*driver.RuleGroupsNamespace, error) { return m.setNamespace(in, m.now(), true) })
}

// setNamespace inserts a namespace, or replaces an existing one if replace is
// set.
func (m *Mock) setNamespace(
	in *driver.RuleGroupsNamespaceInput, now time.Time, replace bool,
) (*driver.RuleGroupsNamespace, error) {
	if _, err := m.getWorkspace(in.WorkspaceID); err != nil {
		return nil, err
	}

	rules, err := checkRulesFile(in.Name, in.Data)
	if err != nil {
		return nil, err
	}

	var result *driver.RuleGroupsNamespace

	err = m.changeWorkspace(in.WorkspaceID, func(w *driver.Workspace) error {
		ns, exists := w.RuleGroups[in.Name]
		if exists && !replace {
			return conflict(kindRuleGroupsNamespace, in.Name,
				"rule groups namespace %s already exists in workspace %s", in.Name, in.WorkspaceID)
		}

		if quotaErr := checkRulesQuota(w, in.Name, rules); quotaErr != nil {
			return quotaErr
		}

		if !exists {
			ns = driver.RuleGroupsNamespace{
				Name:       in.Name,
				Arn:        m.ruleGroupsNamespaceARN(in.WorkspaceID, in.Name),
				CreatedAt:  now,
				Tags:       maps.Clone(in.Tags),
				InstanceID: idgen.UUID(),
			}
		}

		ns.Updated = exists
		ns.Data = in.Data
		ns.RuleCount = rules
		ns.Status = driver.StatusActive
		ns.ModifiedAt = now

		if w.RuleGroups == nil {
			w.RuleGroups = map[string]driver.RuleGroupsNamespace{}
		}

		w.RuleGroups[in.Name] = ns
		result = m.viewNamespace(&ns)

		return nil
	})

	return result, err
}

// DescribeRuleGroupsNamespace returns a copy of a rule-groups namespace.
func (m *Mock) DescribeRuleGroupsNamespace(
	_ context.Context, workspaceID, name string,
) (*driver.RuleGroupsNamespace, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	ns, ok := w.RuleGroups[name]
	if !ok {
		return nil, namespaceNotFound(workspaceID, name)
	}

	return m.viewNamespace(&ns), nil
}

// DeleteRuleGroupsNamespace removes a rule-groups namespace from a workspace.
func (m *Mock) DeleteRuleGroupsNamespace(ctx context.Context, workspaceID, name string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	return m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if _, exists := w.RuleGroups[name]; !exists {
			return namespaceNotFound(workspaceID, name)
		}

		delete(w.RuleGroups, name)

		return nil
	})
}

// ListRuleGroupsNamespaces returns a deterministic page of a workspace's
// rule-groups namespaces, optionally filtered by a name prefix.
func (m *Mock) ListRuleGroupsNamespaces(
	_ context.Context, workspaceID, name string, page driver.Page,
) (namespaces []driver.RuleGroupsNamespace, nextToken string, err error) {
	if pageErr := checkPage(page); pageErr != nil {
		return nil, "", pageErr
	}

	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, "", err
	}

	filtered := make([]driver.RuleGroupsNamespace, 0, len(w.RuleGroups))

	for _, k := range slices.Sorted(maps.Keys(w.RuleGroups)) {
		if strings.HasPrefix(k, name) {
			ns := w.RuleGroups[k]
			filtered = append(filtered, *m.viewNamespace(&ns))
		}
	}

	start, end, next := paginate(len(filtered), page)

	return filtered[start:end], next, nil
}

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
	case !isZeroDuration(r.For) || !isZeroDuration(r.KeepFiringFor):
		return malformedRules("group %q, rule %q: 'for' and 'keep_firing_for' are invalid in a recording rule", group, r.Record)
	case len(r.Annotations) > 0:
		return malformedRules("group %q, rule %q: invalid field 'annotations' in recording rule", group, r.Record)
	case !metricNamePattern.MatchString(r.Record):
		return malformedRules("group %q: invalid recording rule name: %q", group, r.Record)
	default:
		return nil
	}
}

// isZeroDuration reports whether a duration is unset or zero, which Prometheus
// does not tell apart.
func isZeroDuration(s string) bool {
	d, ok := parsePromDuration(s)

	return s == "" || (ok && d == 0)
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
