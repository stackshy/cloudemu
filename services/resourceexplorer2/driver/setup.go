package driver

import "context"

// Setups turns Resource Explorer on and off in several regions at once. Each
// call starts a task and returns its id; the task reports what it did in each
// region.
type Setups interface {
	// CreateResourceExplorerSetup creates an index and a view in each listed
	// region. An aggregator besides the one the account has is AlreadyExists.
	CreateResourceExplorerSetup(ctx context.Context, in CreateSetupInput) (taskID string, err error)
	// DeleteResourceExplorerSetup deletes the index and the views of the listed
	// regions, or of every region.
	DeleteResourceExplorerSetup(ctx context.Context, in DeleteSetupInput) (taskID string, err error)
	// GetResourceExplorerSetup returns what a task did, ordered by region.
	GetResourceExplorerSetup(ctx context.Context, in GetSetupInput) (regions []RegionStatus, nextToken string, err error)
}

// Statuses of a step of a setup task.
const (
	StatusSucceeded  = "SUCCEEDED"
	StatusFailed     = "FAILED"
	StatusInProgress = "IN_PROGRESS"
	StatusSkipped    = "SKIPPED"
)

// StepErrorConflict is the error code of a step that found its name taken.
const StepErrorConflict = "ConflictException"

// CreateSetupInput names the regions to turn on, at most one of them as the
// aggregator, and the view to create in each.
type CreateSetupInput struct {
	Regions           []string
	AggregatorRegions []string
	ViewName          string
}

// DeleteSetupInput names the regions to turn off: a list or all of them.
type DeleteSetupInput struct {
	Regions    []string
	AllRegions bool
}

// GetSetupInput names a setup task.
type GetSetupInput struct {
	Page
	TaskID string
}

// SetupStep is the outcome of the index or the view of a task in one region.
type SetupStep struct {
	Status       string `json:"status"`
	ErrorCode    string `json:"errorCode,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// RegionStatus is the outcome of a task in one region.
type RegionStatus struct {
	Region    string    `json:"region"`
	IndexStep SetupStep `json:"indexStep"`
	Index     *Index    `json:"index,omitempty"`
	ViewStep  SetupStep `json:"viewStep"`
	View      *View     `json:"view,omitempty"`
}
