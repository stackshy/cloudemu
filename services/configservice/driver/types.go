package driver

import "time"

// Recorder / recording-group state.
const (
	RecorderStatusPending = "Pending"
	RecorderStatusSuccess = "Success"
)

// Config-rule lifecycle states. The emulator only ever reports ACTIVE: rule
// creates complete instantly and deletes remove the rule outright, so the
// transient DELETING/EVALUATING states never surface.
const (
	RuleStateActive = "ACTIVE"
)

// Compliance types shared across rules and resources.
const (
	ComplianceCompliant        = "COMPLIANT"
	ComplianceNonCompliant     = "NON_COMPLIANT"
	ComplianceNotApplicable    = "NOT_APPLICABLE"
	ComplianceInsufficientData = "INSUFFICIENT_DATA"
)

// Conformance-pack state. The emulator completes pack creation instantly, so a
// pack is always CREATE_COMPLETE; the transient CREATE_IN_PROGRESS /
// DELETE_IN_PROGRESS states are never observable and are intentionally omitted.
const (
	PackStateCreateComplete = "CREATE_COMPLETE"
)

// RecordingGroup selects which resource types a recorder captures.
type RecordingGroup struct {
	AllSupported               bool
	IncludeGlobalResourceTypes bool
	ResourceTypes              []string
	// RecordingStrategy is one of ALL_SUPPORTED_RESOURCE_TYPES /
	// INCLUSION_BY_RESOURCE_TYPES / EXCLUSION_BY_RESOURCE_TYPES.
	RecordingStrategy    string
	ExclusionByResources []string
}

// Recording frequencies accepted by a recorder's RecordingMode.
const (
	RecordingFrequencyContinuous = "CONTINUOUS"
	RecordingFrequencyDaily      = "DAILY"
)

// RecordingModeOverride overrides the recording frequency for a set of resource
// types.
type RecordingModeOverride struct {
	Description        string
	ResourceTypes      []string
	RecordingFrequency string
}

// RecordingMode controls how frequently a recorder captures resource changes,
// with optional per-resource-type overrides.
type RecordingMode struct {
	RecordingFrequency     string
	RecordingModeOverrides []RecordingModeOverride
}

// ConfigurationRecorder mirrors the customer-managed Config recorder.
type ConfigurationRecorder struct {
	Arn            string
	Name           string
	RoleARN        string
	RecordingGroup *RecordingGroup
	RecordingMode  *RecordingMode
	Tags           map[string]string

	// Runtime status, mutated by Start/StopConfigurationRecorder.
	Recording            bool
	LastStatus           string
	LastStartTime        time.Time
	LastStopTime         time.Time
	LastStatusChangeTime time.Time
}

// ConfigSnapshotDeliveryProperties controls delivery cadence.
type ConfigSnapshotDeliveryProperties struct {
	DeliveryFrequency string
}

// DeliveryChannel routes configuration snapshots/history to S3 (+ optional SNS).
type DeliveryChannel struct {
	Arn                   string
	Name                  string
	S3BucketName          string
	S3KeyPrefix           string
	S3KmsKeyArn           string
	SnsTopicARN           string
	SnapshotDeliveryProps *ConfigSnapshotDeliveryProperties
	Tags                  map[string]string

	// Runtime status. LastStatus is the outcome of the last notification sent to
	// the channel's SNS topic.
	LastStatus           string
	LastStatusChangeTime time.Time
	StreamErrorCode      string
	StreamErrorMessage   string
	// SnapshotDelivery is the outcome of the last configuration snapshot
	// delivery, nil before the first one.
	SnapshotDelivery *DeliveryInfo
}

// Delivery outcomes reported for a delivery channel.
const (
	DeliverySuccess       = "Success"
	DeliveryFailure       = "Failure"
	DeliveryNotApplicable = "Not_Applicable"
)

// DeliveryInfo is the outcome of the last delivery of one kind on a channel.
type DeliveryInfo struct {
	LastStatus         string
	LastErrorCode      string
	LastErrorMessage   string
	LastAttemptTime    time.Time
	LastSuccessfulTime time.Time
}

// RuleSource identifies how a rule is evaluated (AWS managed / custom Lambda /
// custom policy).
type RuleSource struct {
	Owner            string
	SourceIdentifier string
	// SourceDetails carries event/frequency triggers as opaque JSON handled at
	// the wire layer; the mock preserves it verbatim.
	CustomPolicyRuntime string
	PolicyText          string
}

// ConfigRule is a Config rule (managed, custom Lambda, or custom policy).
type ConfigRule struct {
	ConfigRuleArn             string
	ConfigRuleID              string
	ConfigRuleName            string
	Description               string
	Scope                     *RuleScope
	Source                    *RuleSource
	InputParameters           string
	MaximumExecutionFrequency string
	ConfigRuleState           string
	CreatedBy                 string
	Tags                      map[string]string

	// Synthesized evaluation/compliance state.
	Compliance         string
	LastSuccessfulEval time.Time
}

// RuleScope narrows which resources a rule applies to.
type RuleScope struct {
	ComplianceResourceTypes []string
	ComplianceResourceID    string
	TagKey                  string
	TagValue                string
}

// Evaluation is a single compliance evaluation reported via PutEvaluations.
type Evaluation struct {
	// ConfigRuleName is the rule that produced the evaluation. It is filled on
	// read; PutEvaluations takes the rule from the result token.
	ConfigRuleName         string
	ComplianceResourceType string
	ComplianceResourceID   string
	ComplianceType         string
	Annotation             string
	OrderingTimestamp      time.Time
}

// ConformancePack groups rules and remediation into a deployable unit.
type ConformancePack struct {
	ConformancePackArn      string
	ConformancePackID       string
	ConformancePackName     string
	DeliveryS3Bucket        string
	DeliveryS3KeyPrefix     string
	TemplateBody            string
	TemplateS3URI           string
	InputParameters         map[string]string
	CreatedBy               string
	LastUpdateRequestedTime time.Time
	State                   string
	Tags                    map[string]string

	// LastUpdateCompletedTime is when the last create or update finished.
	LastUpdateCompletedTime time.Time
	// Rules maps each rule name in the template to the name of the config rule
	// deployed for it.
	Rules map[string]string

	// Computed on read from the evaluations of the pack's rules.
	Compliance            string
	Score                 string
	CompliantRuleCount    int32
	NonCompliantRuleCount int32
}

// ComplianceFilter narrows a conformance pack compliance read. Empty fields do
// not filter.
type ComplianceFilter struct {
	ConfigRuleNames []string
	ComplianceType  string
	ResourceType    string
	ResourceIDs     []string
}

// DiscoveredFilter narrows ListDiscoveredResources. ResourceName cannot be
// combined with resource ids.
type DiscoveredFilter struct {
	ResourceName   string
	IncludeDeleted bool
}

// HistoryWindow narrows and orders GetResourceConfigHistory. Zero times do not
// bound the window; an empty Order is OrderReverse.
type HistoryWindow struct {
	Earlier time.Time
	Later   time.Time
	Order   string
}

// Orders of a resource's history.
const (
	OrderReverse = "Reverse" // newest first
	OrderForward = "Forward" // oldest first
)

// OrganizationConfigRule is an org-wide managed/custom rule.
type OrganizationConfigRule struct {
	Arn                   string
	Name                  string
	ManagedRuleIdentifier string
	Description           string
	InputParameters       string
	ExcludedAccounts      []string
	MaximumExecutionFreq  string
	LastUpdateTime        time.Time
	Tags                  map[string]string
}

// OrganizationConformancePack is an org-wide conformance pack.
type OrganizationConformancePack struct {
	Arn                 string
	Name                string
	DeliveryS3Bucket    string
	DeliveryS3KeyPrefix string
	TemplateBody        string
	TemplateS3URI       string
	ExcludedAccounts    []string
	InputParameters     map[string]string
	LastUpdateTime      time.Time
	Tags                map[string]string
}

// AccountAggregationSource selects source accounts + regions for an aggregator.
type AccountAggregationSource struct {
	AccountIDs    []string
	AllAwsRegions bool
	AwsRegions    []string
}

// OrganizationAggregationSource aggregates across the whole organization.
type OrganizationAggregationSource struct {
	RoleARN       string
	AllAwsRegions bool
	AwsRegions    []string
}

// ConfigurationAggregator aggregates Config data across accounts/regions.
type ConfigurationAggregator struct {
	Arn                string
	Name               string
	AccountSources     []AccountAggregationSource
	OrganizationSource *OrganizationAggregationSource
	CreatedBy          string
	CreationTime       time.Time
	LastUpdatedTime    time.Time
	Tags               map[string]string
}

// AggregationAuthorization authorizes another account to aggregate this one.
type AggregationAuthorization struct {
	Arn                 string
	AuthorizedAccountID string
	AuthorizedAwsRegion string
	CreationTime        time.Time
	Tags                map[string]string
}

// PendingAggregationRequest is an unaccepted authorization request.
type PendingAggregationRequest struct {
	RequesterAccountID string
	RequesterAwsRegion string
}

// RemediationConfiguration attaches remediation to a config rule.
type RemediationConfiguration struct {
	Arn                      string
	ConfigRuleName           string
	TargetType               string
	TargetID                 string
	TargetVersion            string
	ResourceType             string
	Automatic                bool
	MaximumAutomaticAttempts int32
	RetryAttemptSeconds      int64
	Parameters               map[string]string // each value is a RemediationParameterValue as JSON
	CreatedByService         string
}

// RemediationException suppresses remediation for a specific resource.
type RemediationException struct {
	ConfigRuleName string
	ResourceType   string
	ResourceID     string
	Message        string
	ExpirationTime time.Time
}

// StoredQuery is a saved SelectResourceConfig query.
type StoredQuery struct {
	QueryArn    string
	QueryID     string
	QueryName   string
	Description string
	Expression  string
	Tags        map[string]string
}

// RetentionConfiguration sets how long Config data is retained.
type RetentionConfiguration struct {
	Name                  string
	RetentionPeriodInDays int32
}

// Configuration item states.
const (
	ItemStatusOK         = "OK"
	ItemStatusDiscovered = "ResourceDiscovered"
	ItemStatusDeleted    = "ResourceDeleted"
	// ItemStatusDeletedNotRecorded marks the deletion of a resource whose type the
	// recorder no longer records.
	ItemStatusDeletedNotRecorded = "ResourceDeletedNotRecorded"
)

// ConfigurationItem is a point-in-time record of a resource's configuration.
type ConfigurationItem struct {
	ResourceType        string
	ResourceID          string
	ResourceName        string
	Arn                 string
	AwsRegion           string
	AccountID           string
	ConfigurationState  string
	CaptureTime         time.Time
	Configuration       string
	Tags                map[string]string
	SupplementaryConfig map[string]string
	AvailabilityZone    string
	ResourceCreated     time.Time
	// StateID orders the items of one resource (configurationStateId).
	StateID string
	// Discovered is true when the configuration recorder recorded the item, and
	// false when the caller supplied it with PutResourceConfig.
	Discovered bool
	// Compliance is the resource's compliance across all rules. It is computed
	// by DescribeComplianceByResource and empty elsewhere.
	Compliance string
}

// ResourceKey identifies a resource for BatchGetResourceConfig.
type ResourceKey struct {
	ResourceType string
	ResourceID   string
	// ResourceName and DeletionTime are set on list results only; they are not
	// part of the identity. DeletionTime is zero unless the resource was deleted.
	ResourceName string
	DeletionTime time.Time
	// SourceAccountID and SourceRegion name the source in the aggregate calls.
	// A key without them is about this account and Region.
	SourceAccountID string
	SourceRegion    string
}

// ResourceCount is the number of discovered resources of a type, or of a group
// when the counts were asked for with a GroupByKey.
type ResourceCount struct {
	ResourceType string // empty in a group by account or region
	Count        int64
	GroupName    string // empty without a GroupByKey
}

// Keys GetAggregateDiscoveredResourceCounts groups by.
const (
	GroupByResourceType = "RESOURCE_TYPE"
	GroupByAccountID    = "ACCOUNT_ID"
	GroupByAwsRegion    = "AWS_REGION"
)

// ComplianceSummary tallies the evaluated resources of one type, or of all types
// when ResourceType is empty.
type ComplianceSummary struct {
	ResourceType string
	Compliant    int32
	NonCompliant int32
}

// Tag is a key/value pair. Config uses lists on the wire; the driver uses maps
// internally and converts at the boundary.
type Tag struct {
	Key   string
	Value string
}

// Page carries an opaque continuation token plus a page limit for list ops.
type Page struct {
	NextToken string
	Limit     int32
	// Filter narrows what the list returns; nil returns everything.
	Filter *Filter
}

// Narrow returns the filter of p, the empty one when p has none.
func (p Page) Narrow() Filter {
	if p.Filter == nil {
		return Filter{}
	}

	return *p.Filter
}

// Filter narrows a list read. Each field is read only by the operations it
// names, and its zero value does not filter.
type Filter struct {
	// ComplianceTypes is for DescribeComplianceByConfigRule and ByResource, and
	// for GetComplianceDetailsByConfigRule and ByResource.
	ComplianceTypes []string
	// Pack is for GetConformancePackComplianceDetails and
	// DescribeConformancePackCompliance.
	Pack ComplianceFilter
	// Discovered is for ListDiscoveredResources.
	Discovered DiscoveredFilter
	// Window is for GetResourceConfigHistory.
	Window HistoryWindow
	// GroupByKey is for GetAggregateDiscoveredResourceCounts.
	GroupByKey string
}
