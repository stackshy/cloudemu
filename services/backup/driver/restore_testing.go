package driver

import (
	"context"
	"time"
)

// The JSON names of the nested blocks below are the AWS Backup wire names: they
// are stored and returned verbatim.

// RestoreTestingRecoveryPointSelection says which recovery points a restore
// testing plan picks from.
type RestoreTestingRecoveryPointSelection struct {
	Algorithm           string   `json:"Algorithm,omitempty"`
	IncludeVaults       []string `json:"IncludeVaults,omitempty"`
	ExcludeVaults       []string `json:"ExcludeVaults,omitempty"`
	RecoveryPointTypes  []string `json:"RecoveryPointTypes,omitempty"`
	SelectionWindowDays int32    `json:"SelectionWindowDays,omitempty"`
}

// RestoreTestingPlan is a restore testing plan. Its schedule never runs.
type RestoreTestingPlan struct {
	Name               string                                `json:"name"`
	Arn                string                                `json:"arn"`
	CreatorRequestID   string                                `json:"creatorRequestId,omitempty"`
	ScheduleExpression string                                `json:"scheduleExpression"`
	ScheduleTimezone   string                                `json:"scheduleTimezone,omitempty"`
	StartWindowHours   int32                                 `json:"startWindowHours,omitempty"`
	Selection          *RestoreTestingRecoveryPointSelection `json:"selection,omitempty"`
	CreationTime       time.Time                             `json:"creationTime"`
	LastUpdateTime     time.Time                             `json:"lastUpdateTime"`
	Tags               map[string]string                     `json:"tags,omitempty"`
}

// KeyValue is a key/value condition on a protected resource's tags.
type KeyValue struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

// ProtectedResourceConditions filters the resources of a restore testing
// selection by tag.
type ProtectedResourceConditions struct {
	StringEquals    []KeyValue `json:"StringEquals,omitempty"`
	StringNotEquals []KeyValue `json:"StringNotEquals,omitempty"`
}

// RestoreTestingSelection assigns protected resources to a restore testing plan.
type RestoreTestingSelection struct {
	PlanName              string                       `json:"planName"`
	Name                  string                       `json:"name"`
	CreatorRequestID      string                       `json:"creatorRequestId,omitempty"`
	IamRoleArn            string                       `json:"iamRoleArn"`
	ProtectedResourceType string                       `json:"protectedResourceType"`
	ProtectedResourceArns []string                     `json:"protectedResourceArns,omitempty"`
	Conditions            *ProtectedResourceConditions `json:"conditions,omitempty"`
	MetadataOverrides     map[string]string            `json:"metadataOverrides,omitempty"`
	ValidationWindowHours int32                        `json:"validationWindowHours,omitempty"`
	CreationTime          time.Time                    `json:"creationTime"`
	LastUpdateTime        time.Time                    `json:"lastUpdateTime"`

	// PlanArn is the ARN of the plan, filled in on every read.
	PlanArn string `json:"-"`
}

// UpdateRestoreTestingPlanInput is the input to UpdateRestoreTestingPlan. A nil
// member keeps the current value.
type UpdateRestoreTestingPlanInput struct {
	Name               string
	ScheduleExpression *string
	ScheduleTimezone   *string
	StartWindowHours   *int32
	Selection          *RestoreTestingRecoveryPointSelection
}

// UpdateRestoreTestingSelectionInput is the input to
// UpdateRestoreTestingSelection. A nil member keeps the current value.
type UpdateRestoreTestingSelectionInput struct {
	PlanName              string
	Name                  string
	IamRoleArn            *string
	ProtectedResourceArns []string
	Conditions            *ProtectedResourceConditions
	MetadataOverrides     map[string]string
	ValidationWindowHours *int32
}

// RestoreTesting is the restore testing plan and selection surface.
type RestoreTesting interface {
	CreateRestoreTestingPlan(ctx context.Context, in *RestoreTestingPlan) (*RestoreTestingPlan, error)
	GetRestoreTestingPlan(ctx context.Context, name string) (*RestoreTestingPlan, error)
	UpdateRestoreTestingPlan(ctx context.Context, in *UpdateRestoreTestingPlanInput) (*RestoreTestingPlan, error)
	DeleteRestoreTestingPlan(ctx context.Context, name string) error
	ListRestoreTestingPlans(ctx context.Context, page Page) (plans []*RestoreTestingPlan, nextToken string, err error)

	CreateRestoreTestingSelection(ctx context.Context, in *RestoreTestingSelection) (*RestoreTestingSelection, error)
	GetRestoreTestingSelection(ctx context.Context, planName, name string) (*RestoreTestingSelection, error)
	UpdateRestoreTestingSelection(ctx context.Context, in *UpdateRestoreTestingSelectionInput) (*RestoreTestingSelection, error)
	DeleteRestoreTestingSelection(ctx context.Context, planName, name string) error
	ListRestoreTestingSelections(
		ctx context.Context, planName string, page Page) (selections []*RestoreTestingSelection, nextToken string, err error)
}
