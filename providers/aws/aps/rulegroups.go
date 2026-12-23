package aps

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// maxRulesPerWorkspace is the default quota of rules across all of a
// workspace's rule-groups namespaces.
const maxRulesPerWorkspace = 2000

func (m *Mock) viewNamespace(ns *driver.RuleGroupsNamespace) *driver.RuleGroupsNamespace {
	out := *ns
	out.Tags = maps.Clone(ns.Tags)
	out.Status = m.observe(ns.Status, ns.CreatedAt, ns.ModifiedAt)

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
	if err := checkNamespaceName(in.Name); err != nil {
		return nil, err
	}

	now := m.now()

	return idempotency.Do(ctx, m.rgTokens, idempotency.Scoped(in.ClientToken, in.WorkspaceID, in.Name), now,
		func(ctx context.Context, _ string) (*driver.RuleGroupsNamespace, error) {
			return m.DescribeRuleGroupsNamespace(ctx, in.WorkspaceID, in.Name)
		},
		func() (*driver.RuleGroupsNamespace, error) { return m.setNamespace(in, now, false) },
		func(ns *driver.RuleGroupsNamespace) string { return ns.Arn })
}

// PutRuleGroupsNamespace creates or replaces a rule-groups namespace. On replace
// the arn, createdAt and tags are preserved and the definition blob and
// modifiedAt are updated.
func (m *Mock) PutRuleGroupsNamespace(
	_ context.Context, in *driver.RuleGroupsNamespaceInput,
) (*driver.RuleGroupsNamespace, error) {
	if err := checkNamespaceName(in.Name); err != nil {
		return nil, err
	}

	return m.setNamespace(in, m.now(), true)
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
				Name:      in.Name,
				Arn:       m.ruleGroupsNamespaceARN(in.WorkspaceID, in.Name),
				CreatedAt: now,
				Tags:      maps.Clone(in.Tags),
			}
		}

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
func (m *Mock) DeleteRuleGroupsNamespace(_ context.Context, workspaceID, name string) error {
	err := m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if _, exists := w.RuleGroups[name]; !exists {
			return namespaceNotFound(workspaceID, name)
		}

		delete(w.RuleGroups, name)

		return nil
	})
	if err != nil {
		return err
	}

	// The token's id is the name-derived ARN, so drop it: a same-name namespace
	// created later by another request must not replay to this token.
	m.rgTokens.Forget(m.ruleGroupsNamespaceARN(workspaceID, name))

	return nil
}

// ListRuleGroupsNamespaces returns a deterministic page of a workspace's
// rule-groups namespaces, optionally filtered by a name prefix.
func (m *Mock) ListRuleGroupsNamespaces(
	_ context.Context, workspaceID, name string, page driver.Page,
) (namespaces []driver.RuleGroupsNamespace, nextToken string, err error) {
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
