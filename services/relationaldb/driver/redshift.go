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
}
