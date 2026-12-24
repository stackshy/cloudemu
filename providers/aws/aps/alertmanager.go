package aps

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

func alertManagerNotFound(workspaceID string) error {
	return notFound(kindWorkspace, workspaceID, "alert manager definition not found in workspace %s", workspaceID)
}

func (m *Mock) viewAlertManager(d *driver.AlertManagerDefinition) *driver.AlertManagerDefinition {
	out := clone(d)
	out.Status = m.observe(d.Status, d.CreatedAt, d.ModifiedAt)

	return out
}

// CreateAlertManagerDefinition sets the workspace's alert-manager definition,
// directly in the ACTIVE state. The definition is validated and then stored
// verbatim. A definition already present yields a ConflictException.
func (m *Mock) CreateAlertManagerDefinition(
	_ context.Context, workspaceID, data string,
) (*driver.AlertManagerDefinition, error) {
	return m.setAlertManager(workspaceID, data, false)
}

// PutAlertManagerDefinition creates or replaces the workspace's alert-manager
// definition. On replace the createdAt is preserved; the blob and modifiedAt are
// updated.
func (m *Mock) PutAlertManagerDefinition(
	_ context.Context, workspaceID, data string,
) (*driver.AlertManagerDefinition, error) {
	return m.setAlertManager(workspaceID, data, true)
}

func (m *Mock) setAlertManager(workspaceID, data string, replace bool) (*driver.AlertManagerDefinition, error) {
	if _, err := m.getWorkspace(workspaceID); err != nil {
		return nil, err
	}

	if err := checkAlertManagerDefinition(workspaceID, data); err != nil {
		return nil, err
	}

	var result *driver.AlertManagerDefinition

	err := m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		now := m.now()
		def := &driver.AlertManagerDefinition{Data: data, Status: driver.StatusActive, CreatedAt: now, ModifiedAt: now}

		if w.AlertManager != nil {
			if !replace {
				return conflict(kindWorkspace, workspaceID, "alert manager definition already exists in workspace %s", workspaceID)
			}

			def.CreatedAt = w.AlertManager.CreatedAt
		}

		w.AlertManager = def
		result = m.viewAlertManager(def)

		return nil
	})

	return result, err
}

// DescribeAlertManagerDefinition returns a copy of the workspace's alert-manager
// definition.
func (m *Mock) DescribeAlertManagerDefinition(
	_ context.Context, workspaceID string,
) (*driver.AlertManagerDefinition, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	if w.AlertManager == nil {
		return nil, alertManagerNotFound(workspaceID)
	}

	return m.viewAlertManager(w.AlertManager), nil
}

// DeleteAlertManagerDefinition removes the workspace's alert-manager definition.
func (m *Mock) DeleteAlertManagerDefinition(_ context.Context, workspaceID string) error {
	return m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if w.AlertManager == nil {
			return alertManagerNotFound(workspaceID)
		}

		w.AlertManager = nil

		return nil
	})
}
