// Package driver defines the interface for CloudFormation stacks, change sets
// and templates.
package driver

import "context"

// API is the CloudFormation API of one account and region.
// providers/aws/cloudformation implements it.
//
//cloudemu:primary
type API interface {
	CreateStack(ctx context.Context, in *CreateStackInput) (*Stack, error)
	UpdateStack(ctx context.Context, in *UpdateStackInput) (*Stack, error)
	ContinueUpdateRollback(ctx context.Context, in *ContinueUpdateRollbackInput) error
	DeleteStack(ctx context.Context, in *DeleteStackInput) error
	DescribeStacks(ctx context.Context, stackName string) ([]Stack, error)
	DescribeStackEvents(ctx context.Context, stackName string) ([]StackEvent, error)
	ListStacks(ctx context.Context, statusFilter []string) ([]StackSummary, error)
	DescribeStackResources(ctx context.Context, stackName string) ([]StackResource, error)
	ListStackResources(ctx context.Context, stackName string) ([]StackResource, error)
	GetTemplate(ctx context.Context, stackName string) (string, error)
	ValidateTemplate(ctx context.Context, in *ValidateTemplateInput) (*TemplateSummary, error)
	GetTemplateSummary(ctx context.Context, in *GetTemplateSummaryInput) (*TemplateSummary, error)

	CreateChangeSet(ctx context.Context, in *CreateChangeSetInput) (*ChangeSet, error)
	DescribeChangeSet(ctx context.Context, in *DescribeChangeSetInput) (*ChangeSet, error)
	ListChangeSets(ctx context.Context, in *ListChangeSetsInput) (*ChangeSetList, error)
	ExecuteChangeSet(ctx context.Context, in *ExecuteChangeSetInput) error
	DeleteChangeSet(ctx context.Context, in *DeleteChangeSetInput) error

	ListExports(ctx context.Context, nextToken string) (*ExportList, error)
	ListImports(ctx context.Context, in *ListImportsInput) (*ImportList, error)
	UpdateTerminationProtection(ctx context.Context, in *UpdateTerminationProtectionInput) (string, error)
	DescribeAccountLimits(ctx context.Context, nextToken string) ([]AccountLimit, error)
	EstimateTemplateCost(ctx context.Context, in *EstimateTemplateCostInput) (string, error)

	SetStackPolicy(ctx context.Context, in *SetStackPolicyInput) error
	GetStackPolicy(ctx context.Context, stackName string) (string, error)
	CancelUpdateStack(ctx context.Context, in *CancelUpdateStackInput) error
	RollbackStack(ctx context.Context, in *RollbackStackInput) (string, error)
}
