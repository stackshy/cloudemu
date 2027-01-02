package aps

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// opQueryLogging scopes a CreateQueryLoggingConfiguration client token.
const opQueryLogging = "query-logging"

func queryLoggingNotFound(workspaceID string) error {
	return notFound(kindWorkspace, workspaceID, "query logging configuration not found in workspace %s", workspaceID)
}

func (m *Mock) viewQueryLogging(q *driver.QueryLoggingConfiguration) *driver.QueryLoggingConfiguration {
	out := copyQueryLogging(q)
	out.Status = m.observe(q.Status, q.Updated, q.ModifiedAt)

	return out
}

// checkDestinations checks that there is exactly one complete destination.
func checkDestinations(in []driver.QueryLoggingDestination) error {
	if len(in) != 1 {
		return validation("destinations", "destinations must contain exactly one element")
	}

	if err := checkLogGroupArn(in[0].LogGroupArn); err != nil {
		return err
	}

	if in[0].QSPThreshold == nil || *in[0].QSPThreshold < 0 {
		return validation("qspThreshold", "qspThreshold is required and must not be negative")
	}

	return nil
}

// CreateQueryLoggingConfiguration sets the workspace's query-logging
// configuration, directly in the ACTIVE state. A configuration already present
// yields a ConflictException, unless the ClientToken shows the request is a
// retry of the one that created it.
func (m *Mock) CreateQueryLoggingConfiguration(
	ctx context.Context, in *driver.QueryLoggingConfigurationInput,
) (*driver.QueryLoggingConfiguration, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if err := checkDestinations(in.Destinations); err != nil {
		return nil, err
	}

	token := idempotency.Scoped(in.ClientToken, opQueryLogging, in.WorkspaceID)

	return idempotency.Do(ctx, m.rgTokens, token, m.now(),
		func(ctx context.Context, instance string) (*driver.QueryLoggingConfiguration, error) {
			q, err := m.DescribeQueryLoggingConfiguration(ctx, in.WorkspaceID)
			if err == nil && q.InstanceID != instance {
				return nil, queryLoggingNotFound(in.WorkspaceID)
			}

			return q, err
		},
		func() (*driver.QueryLoggingConfiguration, error) { return m.createQueryLogging(in) },
		func(q *driver.QueryLoggingConfiguration) string { return q.InstanceID })
}

func (m *Mock) createQueryLogging(in *driver.QueryLoggingConfigurationInput) (*driver.QueryLoggingConfiguration, error) {
	var result *driver.QueryLoggingConfiguration

	err := m.changeWorkspace(in.WorkspaceID, func(w *driver.Workspace) error {
		if w.QueryLogging != nil {
			return conflict(kindWorkspace, in.WorkspaceID,
				"query logging configuration already exists in workspace %s", in.WorkspaceID)
		}

		now := m.now()
		w.QueryLogging = &driver.QueryLoggingConfiguration{
			Destinations: copyDestinations(in.Destinations), Status: driver.StatusActive, CreatedAt: now, ModifiedAt: now,
			InstanceID: idgen.UUID(),
		}
		result = m.viewQueryLogging(w.QueryLogging)

		return nil
	})

	return result, err
}

// UpdateQueryLoggingConfiguration replaces the destinations of an existing
// query-logging configuration.
func (m *Mock) UpdateQueryLoggingConfiguration(
	ctx context.Context, in *driver.QueryLoggingConfigurationInput,
) (*driver.QueryLoggingConfiguration, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if err := checkDestinations(in.Destinations); err != nil {
		return nil, err
	}

	if in.ClientToken != "" {
		ctx = driver.WithClientToken(ctx, in.ClientToken)
	}

	return updateOnce(ctx, m, []string{"update-query-logging", in.WorkspaceID},
		func() (*driver.QueryLoggingConfiguration, error) {
			return m.DescribeQueryLoggingConfiguration(ctx, in.WorkspaceID)
		},
		func() (*driver.QueryLoggingConfiguration, error) { return m.updateQueryLogging(in) })
}

func (m *Mock) updateQueryLogging(in *driver.QueryLoggingConfigurationInput) (*driver.QueryLoggingConfiguration, error) {
	var result *driver.QueryLoggingConfiguration

	err := m.changeWorkspace(in.WorkspaceID, func(w *driver.Workspace) error {
		if w.QueryLogging == nil {
			return queryLoggingNotFound(in.WorkspaceID)
		}

		w.QueryLogging.Destinations = copyDestinations(in.Destinations)
		w.QueryLogging.ModifiedAt, w.QueryLogging.Updated = m.now(), true
		result = m.viewQueryLogging(w.QueryLogging)

		return nil
	})

	return result, err
}

// DescribeQueryLoggingConfiguration returns a copy of the workspace's
// query-logging configuration.
func (m *Mock) DescribeQueryLoggingConfiguration(
	_ context.Context, workspaceID string,
) (*driver.QueryLoggingConfiguration, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	if w.QueryLogging == nil {
		return nil, queryLoggingNotFound(workspaceID)
	}

	return m.viewQueryLogging(w.QueryLogging), nil
}

// DeleteQueryLoggingConfiguration removes the workspace's query-logging
// configuration.
func (m *Mock) DeleteQueryLoggingConfiguration(ctx context.Context, workspaceID string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	return m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if w.QueryLogging == nil {
			return queryLoggingNotFound(workspaceID)
		}

		w.QueryLogging = nil

		return nil
	})
}
