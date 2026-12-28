package driver

import "time"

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
