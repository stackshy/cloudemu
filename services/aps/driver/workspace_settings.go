package driver

import "time"

// NoPolicyRevision is the revision id that means "the workspace has no resource
// policy yet" on a PutResourcePolicy.
const NoPolicyRevision = "NO_POLICY"

// QueryLoggingDestination is where a workspace logs its expensive queries: a
// CloudWatch Logs group, and the Query Samples Processed threshold above which a
// query is logged.
type QueryLoggingDestination struct {
	LogGroupArn  string
	QSPThreshold *int64
}

// QueryLoggingConfiguration is the single query-logging configuration of a
// workspace.
type QueryLoggingConfiguration struct {
	Destinations []QueryLoggingDestination
	Status       string
	CreatedAt    time.Time
	ModifiedAt   time.Time

	// Updated reports that the last write changed the resource and did not create
	// it. Two writes can have the same time, so the times do not tell.
	Updated bool

	// InstanceID is new on every create, so a client token recorded for one
	// configuration never replays to a later one that took its place.
	InstanceID string
}

// QueryLoggingConfigurationInput is the input to Create- and
// UpdateQueryLoggingConfiguration.
type QueryLoggingConfigurationInput struct {
	WorkspaceID  string
	Destinations []QueryLoggingDestination
	ClientToken  string
}

// LabelSetLimit caps the active series matching one label set. Both members are
// required, so nil means missing. An empty LabelSet is the default bucket: series
// that match no other label set.
type LabelSetLimit struct {
	LabelSet map[string]string
	Limits   *LabelSetLimits
}

// LabelSetLimits are the limits of one label set.
type LabelSetLimits struct {
	MaxSeries *int64
}

// WorkspaceConfiguration is a workspace's retention, ingestion and rule
// evaluation settings. Every workspace has one, so it is never "not found".
type WorkspaceConfiguration struct {
	Status                        string
	RetentionPeriodInDays         int32
	OutOfOrderTimeWindowInSeconds int32
	RuleQueryOffsetInSeconds      int32
	LimitsPerLabelSet             []LabelSetLimit
	ModifiedAt                    time.Time
}

// UpdateWorkspaceConfigurationInput is the input to
// UpdateWorkspaceConfiguration. A nil member is left unchanged; a non-nil
// LimitsPerLabelSet replaces the whole list, so an empty one clears it.
type UpdateWorkspaceConfigurationInput struct {
	WorkspaceID                   string
	RetentionPeriodInDays         *int32
	OutOfOrderTimeWindowInSeconds *int32
	RuleQueryOffsetInSeconds      *int32
	LimitsPerLabelSet             []LabelSetLimit
}

// ResourcePolicy is the resource-based policy attached to a workspace. Document
// is carried verbatim. RevisionID changes on every put.
type ResourcePolicy struct {
	Document   string
	Status     string
	RevisionID string
	CreatedAt  time.Time
	ModifiedAt time.Time

	// Updated reports that the last write changed the resource and did not create
	// it. Two writes can have the same time, so the times do not tell.
	Updated bool
}

// PutResourcePolicyInput is the input to PutResourcePolicy. An empty RevisionID
// updates the policy whatever its current revision.
type PutResourcePolicyInput struct {
	WorkspaceID string
	Document    string
	RevisionID  string
	ClientToken string
}
