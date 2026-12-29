package driver

import (
	"context"
	"time"
)

// PendingMaintenanceAction describes one pending maintenance action queued
// for an RDS DB instance or DB cluster.
type PendingMaintenanceAction struct {
	Action               string
	AutoAppliedAfterDate *time.Time
	CurrentApplyDate     *time.Time
	Description          string
	ForcedApplyDate      *time.Time
	OptInStatus          string
}

// ResourcePendingMaintenanceActions groups the pending maintenance actions
// for a single RDS resource identified by its ARN.
type ResourcePendingMaintenanceActions struct {
	ResourceIdentifier              string
	PendingMaintenanceActionDetails []PendingMaintenanceAction
}

// DescribePendingMaintenanceActionsInput filters PendingMaintenanceActions
// queries by resource ARN and/or db-instance-id / db-cluster-id filters.
type DescribePendingMaintenanceActionsInput struct {
	ResourceIdentifier string
	Filters            map[string][]string
}

// ApplyPendingMaintenanceActionInput identifies a pending maintenance action
// and the opt-in type ("immediate", "next-maintenance", or "undo-opt-in").
type ApplyPendingMaintenanceActionInput struct {
	ResourceIdentifier string
	ApplyAction        string
	OptInType          string
}

// PendingMaintenanceActions is an optional capability implemented by
// relational-database providers that expose AWS RDS pending maintenance
// action inspection and opt-in scheduling.
type PendingMaintenanceActions interface {
	DescribePendingMaintenanceActions(
		ctx context.Context, input DescribePendingMaintenanceActionsInput,
	) ([]ResourcePendingMaintenanceActions, error)
	ApplyPendingMaintenanceAction(
		ctx context.Context, input ApplyPendingMaintenanceActionInput,
	) (*ResourcePendingMaintenanceActions, error)
}
