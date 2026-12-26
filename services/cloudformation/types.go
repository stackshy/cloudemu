package cloudformation

import "github.com/stackshy/cloudemu/v2/services/cloudformation/driver"

// Stack status values, a subset of the real CloudFormation set covering the
// lifecycle the emulator models.
const (
	StatusCreateInProgress   = "CREATE_IN_PROGRESS"
	StatusCreateComplete     = "CREATE_COMPLETE"
	StatusCreateFailed       = "CREATE_FAILED"
	StatusRollbackInProgress = "ROLLBACK_IN_PROGRESS"
	StatusRollbackComplete   = "ROLLBACK_COMPLETE"
	StatusRollbackFailed     = "ROLLBACK_FAILED"

	StatusUpdateInProgress         = "UPDATE_IN_PROGRESS"
	StatusUpdateComplete           = "UPDATE_COMPLETE"
	StatusUpdateFailed             = "UPDATE_FAILED"
	StatusUpdateRollbackInProgress = "UPDATE_ROLLBACK_IN_PROGRESS"
	StatusUpdateRollbackComplete   = "UPDATE_ROLLBACK_COMPLETE"
	StatusUpdateRollbackFailed     = "UPDATE_ROLLBACK_FAILED"

	StatusUpdateCompleteCleanupInProgress         = "UPDATE_COMPLETE_CLEANUP_IN_PROGRESS"
	StatusUpdateRollbackCompleteCleanupInProgress = "UPDATE_ROLLBACK_COMPLETE_CLEANUP_IN_PROGRESS"

	StatusDeleteInProgress = "DELETE_IN_PROGRESS"
	StatusDeleteComplete   = "DELETE_COMPLETE"
	StatusDeleteFailed     = "DELETE_FAILED"
)

// Resource status values recorded on each stack resource and its events.
const (
	ResourceCreateInProgress = "CREATE_IN_PROGRESS"
	ResourceCreateComplete   = "CREATE_COMPLETE"
	ResourceCreateFailed     = "CREATE_FAILED"
	ResourceUpdateInProgress = "UPDATE_IN_PROGRESS"
	ResourceUpdateComplete   = "UPDATE_COMPLETE"
	ResourceUpdateFailed     = "UPDATE_FAILED"
	ResourceDeleteInProgress = "DELETE_IN_PROGRESS"
	ResourceDeleteComplete   = "DELETE_COMPLETE"
	ResourceDeleteFailed     = "DELETE_FAILED"
	ResourceDeleteSkipped    = "DELETE_SKIPPED"
)

// DeleteStack DeletionMode values.
const (
	DeletionModeStandard    = "STANDARD"
	DeletionModeForceDelete = "FORCE_DELETE_STACK"
)

// The API and its types live in the driver package; these names stay for the
// library users of this package.

type (
	API                              = driver.API
	AccountLimit                     = driver.AccountLimit
	CancelUpdateStackInput           = driver.CancelUpdateStackInput
	ChangeDetail                     = driver.ChangeDetail
	ChangeSet                        = driver.ChangeSet
	ChangeSetList                    = driver.ChangeSetList
	ChangeTarget                     = driver.ChangeTarget
	ContinueUpdateRollbackInput      = driver.ContinueUpdateRollbackInput
	CreateChangeSetInput             = driver.CreateChangeSetInput
	CreateStackInput                 = driver.CreateStackInput
	DeleteChangeSetInput             = driver.DeleteChangeSetInput
	DeleteStackInput                 = driver.DeleteStackInput
	DescribeChangeSetInput           = driver.DescribeChangeSetInput
	EstimateTemplateCostInput        = driver.EstimateTemplateCostInput
	ExecuteChangeSetInput            = driver.ExecuteChangeSetInput
	Export                           = driver.Export
	ExportList                       = driver.ExportList
	GetTemplateSummaryInput          = driver.GetTemplateSummaryInput
	ImportList                       = driver.ImportList
	ListChangeSetsInput              = driver.ListChangeSetsInput
	ListImportsInput                 = driver.ListImportsInput
	Output                           = driver.Output
	Parameter                        = driver.Parameter
	ResourceChange                   = driver.ResourceChange
	RollbackStackInput               = driver.RollbackStackInput
	SetStackPolicyInput              = driver.SetStackPolicyInput
	Stack                            = driver.Stack
	StackEvent                       = driver.StackEvent
	StackResource                    = driver.StackResource
	StackSummary                     = driver.StackSummary
	TemplateParameter                = driver.TemplateParameter
	TemplateSummary                  = driver.TemplateSummary
	UpdateStackInput                 = driver.UpdateStackInput
	UpdateTerminationProtectionInput = driver.UpdateTerminationProtectionInput
	ValidateTemplateInput            = driver.ValidateTemplateInput
)
