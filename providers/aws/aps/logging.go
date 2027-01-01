package aps

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

func loggingNotFound(workspaceID string) error {
	return notFound(kindWorkspace, workspaceID, "logging configuration not found in workspace %s", workspaceID)
}

func (m *Mock) viewLogging(l *driver.LoggingConfiguration) *driver.LoggingConfiguration {
	out := clone(l)
	out.Status = m.observe(l.Status, l.Updated, l.ModifiedAt)

	return out
}

// CreateLoggingConfiguration sets the workspace's logging configuration,
// directly in the ACTIVE state. A configuration already present yields a
// ConflictException.
func (m *Mock) CreateLoggingConfiguration(
	ctx context.Context, workspaceID, logGroupArn string,
) (*driver.LoggingConfiguration, error) {
	if err := checkClientToken(ctx, ""); err != nil {
		return nil, err
	}

	if err := checkLogGroupArn(logGroupArn); err != nil {
		return nil, err
	}

	var result *driver.LoggingConfiguration

	err := m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if w.Logging != nil {
			return conflict(kindWorkspace, workspaceID, "logging configuration already exists in workspace %s", workspaceID)
		}

		now := m.now()
		w.Logging = &driver.LoggingConfiguration{
			LogGroupArn: logGroupArn, Status: driver.StatusActive, CreatedAt: now, ModifiedAt: now,
		}
		result = m.viewLogging(w.Logging)

		return nil
	})

	return result, err
}

// UpdateLoggingConfiguration replaces the log-group ARN of an existing logging
// configuration, preserving createdAt and bumping modifiedAt.
func (m *Mock) UpdateLoggingConfiguration(
	ctx context.Context, workspaceID, logGroupArn string,
) (*driver.LoggingConfiguration, error) {
	if err := checkClientToken(ctx, ""); err != nil {
		return nil, err
	}

	if err := checkLogGroupArn(logGroupArn); err != nil {
		return nil, err
	}

	return updateOnce(ctx, m, []string{"update-logging", workspaceID},
		func() (*driver.LoggingConfiguration, error) { return m.DescribeLoggingConfiguration(ctx, workspaceID) },
		func() (*driver.LoggingConfiguration, error) { return m.updateLogging(workspaceID, logGroupArn) })
}

func (m *Mock) updateLogging(workspaceID, logGroupArn string) (*driver.LoggingConfiguration, error) {
	var result *driver.LoggingConfiguration

	err := m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if w.Logging == nil {
			return loggingNotFound(workspaceID)
		}

		w.Logging.LogGroupArn = logGroupArn
		w.Logging.ModifiedAt, w.Logging.Updated = m.now(), true
		result = m.viewLogging(w.Logging)

		return nil
	})

	return result, err
}

// DescribeLoggingConfiguration returns a copy of the workspace's logging
// configuration.
func (m *Mock) DescribeLoggingConfiguration(
	_ context.Context, workspaceID string,
) (*driver.LoggingConfiguration, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	if w.Logging == nil {
		return nil, loggingNotFound(workspaceID)
	}

	return m.viewLogging(w.Logging), nil
}

// DeleteLoggingConfiguration removes the workspace's logging configuration.
func (m *Mock) DeleteLoggingConfiguration(ctx context.Context, workspaceID string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	return m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if w.Logging == nil {
			return loggingNotFound(workspaceID)
		}

		w.Logging = nil

		return nil
	})
}
