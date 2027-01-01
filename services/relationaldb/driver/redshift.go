package driver

import (
	"context"
	"time"
)

// RedshiftParameterGroup is a cluster parameter group.
type RedshiftParameterGroup struct {
	Name        string
	Family      string
	Description string
	// Parameters holds the group's engine parameters keyed by name. A freshly
	// created group is seeded with the family's engine-default values; a
	// ModifyClusterParameterGroup override flips a parameter's Source to "user".
	Parameters map[string]Parameter
	// Tags is filled from the ARN-keyed tag store on read and never stored.
	Tags map[string]string `json:"-"`
}

// RedshiftSubnetGroup is a cluster subnet group.
type RedshiftSubnetGroup struct {
	Name        string
	Description string
	SubnetIDs   []string
	// VPCID is derived from the member subnets (real Redshift infers it rather
	// than taking it as input); empty when no subnet resolver is wired in.
	VPCID string
	// Subnets carries each member subnet with its availability zone, resolved at
	// create time, so DescribeClusterSubnetGroups can emit the full Subnets list.
	Subnets []RedshiftSubnet
	// Tags is filled from the ARN-keyed tag store on read and never stored.
	Tags map[string]string `json:"-"`
}

// RedshiftSubnet is a member subnet of a cluster subnet group with its
// availability zone.
type RedshiftSubnet struct {
	ID               string
	AvailabilityZone string
}

// RedshiftEventSubscription is a Redshift event notification subscription.
type RedshiftEventSubscription struct {
	Name            string
	ARN             string
	CustomerAWSID   string
	SnsTopicARN     string
	Status          string
	SourceType      string
	SourceIDs       []string
	EventCategories []string
	Severity        string
	Enabled         bool
	CreatedAt       time.Time
}

// RedshiftEventSubscriptionConfig is the CreateEventSubscription input.
type RedshiftEventSubscriptionConfig struct {
	Name            string
	SnsTopicARN     string
	SourceType      string
	SourceIDs       []string
	EventCategories []string
	Severity        string
	Enabled         *bool
	Tags            map[string]string
}

// ModifyRedshiftEventSubscriptionInput holds the fields to change. A nil field is
// left as it is.
type ModifyRedshiftEventSubscriptionInput struct {
	SnsTopicARN     *string
	SourceType      *string
	SourceIDs       *[]string
	EventCategories *[]string
	Severity        *string
	Enabled         *bool
}

// RedshiftLoggingStatus is a cluster's audit logging configuration. cloudemu
// runs no queries, so it never writes log files and reports no delivery times.
type RedshiftLoggingStatus struct {
	Enabled         bool
	DestinationType string
	BucketName      string
	S3KeyPrefix     string
	LogExports      []string
}

// RedshiftSecurityGroup is a cluster security group: the legacy access list for
// clusters outside a VPC.
type RedshiftSecurityGroup struct {
	Name              string
	Description       string
	IPRanges          []RedshiftIPRange
	EC2SecurityGroups []RedshiftEC2SecurityGroup
	// Tags is filled from the ARN-keyed tag store on read and never stored.
	Tags map[string]string `json:"-"`
}

// RedshiftIPRange is an ingress rule for a CIDR block.
type RedshiftIPRange struct {
	CIDRIP string
	Status string
}

// RedshiftEC2SecurityGroup is an ingress rule for an EC2 security group.
type RedshiftEC2SecurityGroup struct {
	Name    string
	OwnerID string
	Status  string
}

// RedshiftIngressRule names one ingress rule: a CIDR block, or an EC2 security
// group with its owner account.
type RedshiftIngressRule struct {
	CIDRIP                  string
	EC2SecurityGroupName    string
	EC2SecurityGroupOwnerID string
}

// RedshiftClusterVersion is an engine version a cluster can run.
type RedshiftClusterVersion struct {
	Version              string
	ParameterGroupFamily string
	Description          string
}

// RedshiftOrderableOption is a node type and cluster type that can be ordered.
type RedshiftOrderableOption struct {
	ClusterVersion    string
	ClusterType       string
	NodeType          string
	AvailabilityZones []string
	// SupportedPlatforms applies to every zone of the option.
	SupportedPlatforms []string
}

// RedshiftResizeInput is the ResizeCluster input. An empty field keeps the
// cluster's current value.
type RedshiftResizeInput struct {
	ClusterID     string
	ClusterType   string
	NodeType      string
	NumberOfNodes int
	// Classic asks for a classic resize instead of an elastic one. Nil means it
	// was not given, which is an elastic resize.
	Classic *bool `json:",omitempty"`
}

// RedshiftReservedNodeOffering is a reserved node plan that can be bought.
// Prices are in US dollars.
type RedshiftReservedNodeOffering struct {
	ID       string
	NodeType string
	// Duration is the length of the plan in seconds.
	Duration     int
	OfferingType string
	FixedPrice   float64
	// ReservedNodeOfferingType tells a regular offering from an upgradable one.
	ReservedNodeOfferingType string
	CurrencyCode             string
	// RecurringCharges is empty for an all-upfront plan.
	RecurringCharges []RedshiftRecurringCharge
}

// RedshiftRecurringCharge is a price that is charged again every period.
type RedshiftRecurringCharge struct {
	Amount    float64
	Frequency string
}

// RedshiftReservedNode is a purchased reserved node plan.
type RedshiftReservedNode struct {
	ID        string
	Offering  RedshiftReservedNodeOffering
	NodeCount int
	StartTime time.Time
	// State is worked out on read: active, or retired once the plan has ended.
	State string `json:"-"`
}

// Target action types of a scheduled action.
const (
	RedshiftTargetPauseCluster  = "PauseCluster"
	RedshiftTargetResumeCluster = "ResumeCluster"
	RedshiftTargetResizeCluster = "ResizeCluster"
)

// RedshiftTargetAction is the operation a scheduled action runs.
type RedshiftTargetAction struct {
	// Type is one of the RedshiftTarget constants.
	Type      string
	ClusterID string
	// Resize holds the resize settings of a ResizeCluster action.
	Resize *RedshiftResizeInput `json:",omitempty"`
}

// RedshiftScheduledAction pauses, resumes or resizes a cluster on a schedule.
type RedshiftScheduledAction struct {
	Name        string
	Schedule    string
	IAMRole     string
	Description string
	StartTime   time.Time
	EndTime     time.Time
	Enabled     bool
	Target      RedshiftTargetAction
	// HandledUntil is the time up to which runs have been dealt with.
	HandledUntil time.Time
	// NextInvocations is worked out on read. Empty for a disabled action.
	NextInvocations []time.Time `json:"-"`
}

// RedshiftScheduledActionInput holds the fields to set. On modify, a nil field
// is left as it is.
type RedshiftScheduledActionInput struct {
	Schedule    *string
	IAMRole     *string
	Description *string
	StartTime   *time.Time
	EndTime     *time.Time
	Enable      *bool
	// Targets are the target actions given. More than one is an error.
	Targets []RedshiftTargetAction
}

// RedshiftScheduledActionFilter narrows DescribeScheduledActions. Zero fields
// match everything.
type RedshiftScheduledActionFilter struct {
	Name       string
	TargetType string
	Active     *bool
	// StartTime and EndTime keep only active actions that run between them.
	StartTime time.Time
	EndTime   time.Time
	// Filters maps cluster-identifier or iam-role to the accepted values.
	Filters map[string][]string
}

// RedshiftEvent is one entry of the Redshift event timeline.
type RedshiftEvent struct {
	EventID          string
	SourceIdentifier string
	SourceType       string
	Message          string
	EventCategories  []string
	Severity         string
	Date             time.Time
	// Seq grows with each event recorded, so events of the same time keep their
	// order.
	Seq int
}

// RedshiftEventCategories is the events Redshift publishes for a source type.
type RedshiftEventCategories struct {
	SourceType string
	Events     []RedshiftEventInfo
}

// RedshiftEventInfo describes a kind of event.
type RedshiftEventInfo struct {
	EventID         string
	EventCategories []string
	Description     string
	Severity        string
}

// RedshiftEventsInput filters DescribeEvents. Zero values mean no filter.
type RedshiftEventsInput struct {
	SourceIdentifier string
	SourceType       string
	StartTime        time.Time
	EndTime          time.Time
	// Duration is the window length in minutes.
	Duration int
}

// RedshiftTagFilter selects tags for DescribeTaggedResources. Empty fields
// match everything.
type RedshiftTagFilter struct {
	ResourceName string
	// ResourceType is matched without regard to case.
	ResourceType string
	Keys         []string
	Values       []string
}

// RedshiftTaggedResource is one tag of one resource.
type RedshiftTaggedResource struct {
	ResourceName string
	ResourceType string
	Key          string
	Value        string
}

// RedshiftCredentials is an OPTIONAL capability, discovered by type assertion:
// it issues temporary database credentials for an AWS Redshift cluster.
type RedshiftCredentials interface {
	GetClusterCredentials(ctx context.Context, in ClusterCredentialsInput) (*ClusterCredentials, error)
}

// RedshiftEventSubscriptions is an OPTIONAL capability, discovered by type
// assertion: the event subscriptions of AWS Redshift.
type RedshiftEventSubscriptions interface {
	CreateEventSubscription(ctx context.Context, cfg RedshiftEventSubscriptionConfig) (*RedshiftEventSubscription, error)
	DescribeEventSubscriptions(ctx context.Context, name string) ([]RedshiftEventSubscription, error)
	ModifyEventSubscription(
		ctx context.Context, name string, in ModifyRedshiftEventSubscriptionInput,
	) (*RedshiftEventSubscription, error)
	DeleteEventSubscription(ctx context.Context, name string) error
}

// RedshiftGroups is an OPTIONAL capability, discovered by type assertion: the
// parameter groups and subnet groups of AWS Redshift.
type RedshiftGroups interface {
	CreateClusterParameterGroup(
		ctx context.Context, name, family, description string, tags map[string]string,
	) (*RedshiftParameterGroup, error)
	DescribeClusterParameterGroups(ctx context.Context, names []string) ([]RedshiftParameterGroup, error)
	DeleteClusterParameterGroup(ctx context.Context, name string) error
	ModifyClusterParameterGroup(
		ctx context.Context, name string, params []Parameter,
	) (*RedshiftParameterGroup, error)
	DescribeClusterParameters(ctx context.Context, name string) ([]Parameter, error)
	ResetClusterParameterGroup(
		ctx context.Context, name string, paramNames []string, resetAll bool,
	) (*RedshiftParameterGroup, error)
	CreateClusterSubnetGroup(
		ctx context.Context, name, description string, subnetIDs []string, tags map[string]string,
	) (*RedshiftSubnetGroup, error)
	DescribeClusterSubnetGroups(ctx context.Context, names []string) ([]RedshiftSubnetGroup, error)
	DeleteClusterSubnetGroup(ctx context.Context, name string) error
	// ModifyClusterSubnetGroup replaces the subnets of a group. A nil description
	// stays as it is.
	ModifyClusterSubnetGroup(
		ctx context.Context, name string, description *string, subnetIDs []string,
	) (*RedshiftSubnetGroup, error)
}

// RedshiftPauser is an OPTIONAL capability, discovered by type assertion: it
// pauses and resumes an AWS Redshift cluster.
type RedshiftPauser interface {
	PauseCluster(ctx context.Context, id string) (*Cluster, error)
	ResumeCluster(ctx context.Context, id string) (*Cluster, error)
}

// RedshiftIAMRoles is an OPTIONAL capability, discovered by type assertion: it
// changes the IAM roles of an AWS Redshift cluster. A nil default role stays as
// it is.
type RedshiftIAMRoles interface {
	ModifyClusterIamRoles(
		ctx context.Context, id string, add, remove []string, defaultRole *string,
	) (*Cluster, error)
}

// RedshiftSnapshotModifier is an OPTIONAL capability, discovered by type
// assertion: it changes how long AWS Redshift keeps a snapshot.
type RedshiftSnapshotModifier interface {
	ModifyClusterSnapshot(ctx context.Context, id string, retention *int, force bool) (*ClusterSnapshot, error)
}

// RedshiftTagger is an OPTIONAL capability, discovered by type assertion: the
// tags of an AWS Redshift resource, by ARN.
type RedshiftTagger interface {
	CreateTags(ctx context.Context, resourceName string, tags map[string]string) error
	DeleteTags(ctx context.Context, resourceName string, keys []string) error
	DescribeTags(ctx context.Context, resourceName string) (map[string]string, error)
	// DescribeTaggedResources lists tags across resources.
	DescribeTaggedResources(ctx context.Context, filter *RedshiftTagFilter) ([]RedshiftTaggedResource, error)
}

// RedshiftResizer is an OPTIONAL capability, discovered by type assertion: it
// changes the node type or node count of an AWS Redshift cluster.
type RedshiftResizer interface {
	ResizeCluster(ctx context.Context, in RedshiftResizeInput) (*Cluster, error)
}

// RedshiftLogging is an OPTIONAL capability, discovered by type assertion: the
// audit logging configuration of an AWS Redshift cluster.
type RedshiftLogging interface {
	EnableLogging(ctx context.Context, id string, in *RedshiftLoggingStatus) (*RedshiftLoggingStatus, error)
	DisableLogging(ctx context.Context, id string) (*RedshiftLoggingStatus, error)
	DescribeLoggingStatus(ctx context.Context, id string) (*RedshiftLoggingStatus, error)
}

// RedshiftEvents is an OPTIONAL capability, discovered by type assertion: the
// event timeline of AWS Redshift.
type RedshiftEvents interface {
	DescribeEvents(ctx context.Context, in *RedshiftEventsInput) ([]RedshiftEvent, error)
	// ListEventCategories is the DescribeEventCategories operation.
	ListEventCategories(ctx context.Context, sourceType string) ([]RedshiftEventCategories, error)
}

// RedshiftSecurityGroupFilter selects cluster security groups. An empty field
// filters nothing, and a nil filter selects every group.
type RedshiftSecurityGroupFilter struct {
	Name string
	// TagKeys and TagValues each select the groups with a tag that has one of them.
	TagKeys   []string
	TagValues []string
}

// RedshiftSecurityGroups is an OPTIONAL capability, discovered by type
// assertion: the cluster security groups of AWS Redshift.
type RedshiftSecurityGroups interface {
	CreateClusterSecurityGroup(
		ctx context.Context, name, description string, tags map[string]string,
	) (*RedshiftSecurityGroup, error)
	DescribeClusterSecurityGroups(ctx context.Context, f *RedshiftSecurityGroupFilter) ([]RedshiftSecurityGroup, error)
	DeleteClusterSecurityGroup(ctx context.Context, name string) error
	AuthorizeClusterSecurityGroupIngress(
		ctx context.Context, name string, rule RedshiftIngressRule,
	) (*RedshiftSecurityGroup, error)
	RevokeClusterSecurityGroupIngress(
		ctx context.Context, name string, rule RedshiftIngressRule,
	) (*RedshiftSecurityGroup, error)
}

// RedshiftCatalog is an OPTIONAL capability, discovered by type assertion: the
// engine versions and node types that AWS Redshift offers.
type RedshiftCatalog interface {
	DescribeClusterVersions(ctx context.Context, version, family string) ([]RedshiftClusterVersion, error)
	DescribeOrderableClusterOptions(ctx context.Context, version, nodeType string) ([]RedshiftOrderableOption, error)
}

// RedshiftReservedNodes is an OPTIONAL capability, discovered by type
// assertion: the reserved node plans of AWS Redshift.
type RedshiftReservedNodes interface {
	DescribeReservedNodeOfferings(ctx context.Context, id string) ([]RedshiftReservedNodeOffering, error)
	DescribeReservedNodes(ctx context.Context, id string) ([]RedshiftReservedNode, error)
	// PurchaseReservedNodeOffering buys count nodes. A nil count takes the
	// default, one node.
	PurchaseReservedNodeOffering(ctx context.Context, offeringID string, count *int) (*RedshiftReservedNode, error)
}

// RedshiftScheduledActions is an OPTIONAL capability, discovered by type
// assertion: the scheduled actions of AWS Redshift.
type RedshiftScheduledActions interface {
	CreateScheduledAction(
		ctx context.Context, name string, in RedshiftScheduledActionInput,
	) (*RedshiftScheduledAction, error)
	ModifyScheduledAction(
		ctx context.Context, name string, in RedshiftScheduledActionInput,
	) (*RedshiftScheduledAction, error)
	DescribeScheduledActions(ctx context.Context, f RedshiftScheduledActionFilter) ([]RedshiftScheduledAction, error)
	DeleteScheduledAction(ctx context.Context, name string) error
}
