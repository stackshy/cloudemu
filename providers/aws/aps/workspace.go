package aps

import (
	"context"
	"maps"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// maxWorkspaces is the default quota of workspaces per account and region.
const maxWorkspaces = 25

// CreateWorkspace provisions a new workspace directly in the ACTIVE state with
// stable computed fields (workspaceId, arn, prometheusEndpoint, createdAt). The
// alias is trimmed; the kmsKeyArn and tags are stored as supplied. A repeated
// ClientToken within the dedup window returns the live workspace already minted
// for it (as it reads now, after any update) instead of provisioning a second
// one; once that workspace is deleted the token creates afresh.
func (m *Mock) CreateWorkspace(ctx context.Context, in *driver.CreateWorkspaceInput) (*driver.Workspace, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if in.AliasSet && in.Alias == "" {
		return nil, validation("alias", "alias must have length greater than or equal to 1")
	}

	alias, err := cleanWorkspaceAlias(in.Alias)
	if err != nil {
		return nil, err
	}

	if err := checkTags(in.Tags); err != nil {
		return nil, err
	}

	now := m.now()

	return idempotency.Do(ctx, m.workspaceTokens, in.ClientToken, now, m.DescribeWorkspace,
		func() (*driver.Workspace, error) { return m.createWorkspace(in, alias, now) },
		func(ws *driver.Workspace) string { return ws.WorkspaceID })
}

func (m *Mock) createWorkspace(in *driver.CreateWorkspaceInput, alias string, now time.Time) (*driver.Workspace, error) {
	m.createMu.Lock()
	defer m.createMu.Unlock()

	id := newWorkspaceID()

	if m.workspaces.Len() >= maxWorkspaces {
		return nil, quotaExceeded(kindWorkspace, id, quotaWorkspaces, "Limit exceeded. Maximum workspaces per account.")
	}

	ws := driver.Workspace{
		WorkspaceID:        id,
		Arn:                m.workspaceARN(id),
		Alias:              alias,
		Status:             driver.StatusActive,
		KmsKeyArn:          in.KmsKeyArn,
		PrometheusEndpoint: m.prometheusEndpoint(id),
		CreatedAt:          now,
		Tags:               maps.Clone(in.Tags),
	}

	m.workspaces.Set(id, ws)

	return m.viewWorkspace(&ws), nil
}

// viewWorkspace returns a caller-owned copy of a stored workspace with the
// status observed now.
func (m *Mock) viewWorkspace(w *driver.Workspace) *driver.Workspace {
	out := copyWorkspace(w)
	out.Status = m.observe(w.Status, false, w.CreatedAt)

	return &out
}

// DescribeWorkspace returns a copy of the workspace. The stored workspaceId,
// arn, prometheusEndpoint and createdAt are returned unchanged so repeated reads
// never drift.
func (m *Mock) DescribeWorkspace(_ context.Context, workspaceID string) (*driver.Workspace, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	return m.viewWorkspace(&w), nil
}

// UpdateWorkspaceAlias sets the trimmed workspace alias, leaving the computed
// fields untouched. An empty alias removes it.
func (m *Mock) UpdateWorkspaceAlias(ctx context.Context, workspaceID, alias string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	alias, err := cleanWorkspaceAlias(alias)
	if err != nil {
		return err
	}

	_, err = updateOnce(ctx, m, []string{"update-alias", workspaceID},
		func() (driver.Workspace, error) { return m.getWorkspace(workspaceID) },
		func() (driver.Workspace, error) {
			return driver.Workspace{}, m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
				w.Alias = alias

				return nil
			})
		})

	return err
}

// DeleteWorkspace removes a workspace and all of its child resources. Scrapers
// that write to it are separate resources and stay.
func (m *Mock) DeleteWorkspace(ctx context.Context, workspaceID string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	if !m.workspaces.Delete(workspaceID) {
		return workspaceNotFound(workspaceID)
	}

	return nil
}

// ListWorkspaces returns a deterministic page of workspaces, optionally filtered
// by an alias prefix (trimmed, as the real APS alias filter is).
func (m *Mock) ListWorkspaces(
	_ context.Context, alias string, page driver.Page,
) (workspaces []driver.Workspace, nextToken string, err error) {
	if err := checkPage(page); err != nil {
		return nil, "", err
	}

	alias = strings.TrimSpace(alias)
	stored := m.workspaces.SortedValues()
	filtered := make([]driver.Workspace, 0, len(stored))

	for i := range stored {
		if strings.HasPrefix(stored[i].Alias, alias) {
			filtered = append(filtered, *m.viewWorkspace(&stored[i]))
		}
	}

	start, end, next := paginate(len(filtered), page)

	return filtered[start:end], next, nil
}
