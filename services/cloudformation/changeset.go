package cloudformation

// StatusReviewInProgress is the status of a stack that a CREATE change set
// made and that has not been executed yet.
const StatusReviewInProgress = "REVIEW_IN_PROGRESS"

// Change set types.
const (
	ChangeSetTypeCreate = "CREATE"
	ChangeSetTypeUpdate = "UPDATE"
	ChangeSetTypeImport = "IMPORT"
)

// Change set Status values. Change sets are planned synchronously, so a new
// one is already CREATE_COMPLETE or FAILED when CreateChangeSet returns.
const (
	ChangeSetStatusCreateComplete = "CREATE_COMPLETE"
	ChangeSetStatusFailed         = "FAILED"
)

// Change set ExecutionStatus values.
const (
	ExecutionUnavailable = "UNAVAILABLE"
	ExecutionAvailable   = "AVAILABLE"
	ExecutionInProgress  = "EXECUTE_IN_PROGRESS"
	ExecutionComplete    = "EXECUTE_COMPLETE"
	ExecutionFailed      = "EXECUTE_FAILED"
	ExecutionObsolete    = "OBSOLETE"
)

// OnStackFailure values: what executing a change set does when the stack
// operation fails.
const (
	OnStackFailureRollback  = "ROLLBACK"
	OnStackFailureDoNothing = "DO_NOTHING"
	OnStackFailureDelete    = "DELETE"
)

// Change actions. A property value change also reports one of these as its
// AttributeChangeType.
const (
	ChangeActionAdd    = "Add"
	ChangeActionModify = "Modify"
	ChangeActionRemove = "Remove"
)

// Replacement values of a Modify change.
const (
	ReplacementTrue        = "True"
	ReplacementFalse       = "False"
	ReplacementConditional = "Conditional"
)

// RequiresRecreation values of a change target.
const (
	RecreationNever  = "Never"
	RecreationAlways = "Always"
)

// Resource attributes a change can target.
const (
	AttributeProperties = "Properties"
	AttributeTags       = "Tags"
)

// Change sources: the kind of entity that caused a change.
const (
	SourceDirectModification = "DirectModification"
	SourceParameterReference = "ParameterReference"
	SourceResourceReference  = "ResourceReference"
	SourceResourceAttribute  = "ResourceAttribute"
)

// Evaluation types of a change detail.
const (
	EvaluationStatic  = "Static"
	EvaluationDynamic = "Dynamic"
)

// Policy actions taken on the physical resource of a change.
const (
	PolicyDelete             = "Delete"
	PolicyRetain             = "Retain"
	PolicySnapshot           = "Snapshot"
	PolicyReplaceAndDelete   = "ReplaceAndDelete"
	PolicyReplaceAndRetain   = "ReplaceAndRetain"
	PolicyReplaceAndSnapshot = "ReplaceAndSnapshot"
)
