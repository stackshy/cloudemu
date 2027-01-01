// Package driver defines the interface and types for the Amazon Managed Service
// for Prometheus (APS) control-plane API. It models APS workspaces plus their
// rule-groups namespaces, alert-manager definition, logging and query-logging
// configurations, workspace configuration, resource policy and anomaly
// detectors, the managed collectors (scrapers), and resource tagging.
//
// The emulator is control-plane only: it does not ingest, store or query
// Prometheus metrics. It models the fields clients and IaC tools read back: the
// computed workspace arn, workspaceId (ws-<uuid>), prometheusEndpoint, status
// and createdAt are minted once at create and returned unchanged on every later
// read so a Terraform plan never drifts. Every resource is created directly in
// the ACTIVE state so IaC waiters that block on status do not hang, unless async
// settling is enabled, which reports CREATING/UPDATING first as AWS does. The
// rule-groups, alert-manager and scrape configuration blobs are validated, then
// carried verbatim (as the base64 string the caller sent) so they round-trip
// byte-for-byte.
package driver

import (
	"context"
	"time"
)

// Page is the pagination cursor shared by the list operations.
type Page struct {
	NextToken  string
	MaxResults int32
}

// Workspace status codes. A newly created workspace is ACTIVE so Terraform's
// create waiter (which blocks until status is ACTIVE) completes without the
// real-cloud provisioning wait.
const (
	StatusCreating       = "CREATING"
	StatusActive         = "ACTIVE"
	StatusUpdating       = "UPDATING"
	StatusDeleting       = "DELETING"
	StatusCreationFailed = "CREATION_FAILED"
)

// Workspace is an APS workspace. Arn, WorkspaceID, PrometheusEndpoint, Status
// and CreatedAt are computed once at create and never regenerated, so repeated
// DescribeWorkspace/ListWorkspaces reads never drift. The child resources live
// under the workspace and are removed with it.
type Workspace struct {
	WorkspaceID        string
	Arn                string
	Alias              string
	Status             string
	KmsKeyArn          string
	PrometheusEndpoint string
	CreatedAt          time.Time
	Tags               map[string]string

	RuleGroups   map[string]RuleGroupsNamespace
	AlertManager *AlertManagerDefinition
	Logging      *LoggingConfiguration

	// Configuration is nil until its first update: the workspace has the defaults,
	// which DescribeWorkspaceConfiguration returns.
	Configuration    *WorkspaceConfiguration
	QueryLogging     *QueryLoggingConfiguration
	Policy           *ResourcePolicy
	AnomalyDetectors map[string]AnomalyDetector
}

// RuleGroupsNamespace is a rule-groups namespace under a workspace. Data holds
// the base64 string the caller sent, carried verbatim so it round-trips
// byte-for-byte.
type RuleGroupsNamespace struct {
	Name       string
	Arn        string
	Data       string
	Status     string
	CreatedAt  time.Time
	ModifiedAt time.Time
	Tags       map[string]string

	// RuleCount is the number of rules in Data. It counts toward the
	// rules-per-workspace quota.
	RuleCount int

	// Updated reports that the last write changed the resource and did not create
	// it. Two writes can have the same time, so the times do not tell.
	Updated bool

	// InstanceID is new on every create, so a client token recorded for one
	// namespace never replays to a later one that took its place.
	InstanceID string
}

// AlertManagerDefinition is the single alert-manager definition of a workspace.
// Data holds the base64 string the caller sent, carried verbatim.
type AlertManagerDefinition struct {
	Data       string
	Status     string
	CreatedAt  time.Time
	ModifiedAt time.Time

	// Updated reports that the last write changed the resource and did not create
	// it. Two writes can have the same time, so the times do not tell.
	Updated bool
}

// LoggingConfiguration is the single logging configuration of a workspace.
type LoggingConfiguration struct {
	LogGroupArn string
	Status      string
	CreatedAt   time.Time
	ModifiedAt  time.Time

	// Updated reports that the last write changed the resource and did not create
	// it. Two writes can have the same time, so the times do not tell.
	Updated bool
}

// CreateWorkspaceInput is the input to CreateWorkspace. AliasSet reports that the
// request names an alias: an empty Alias is then an error and not "no alias".
type CreateWorkspaceInput struct {
	Alias       string
	AliasSet    bool
	KmsKeyArn   string
	ClientToken string
	Tags        map[string]string
}

// RuleGroupsNamespaceInput is the input to CreateRuleGroupsNamespace and
// PutRuleGroupsNamespace. Data is the base64 string the caller sent. ClientToken
// is only meaningful on CreateRuleGroupsNamespace (Put is create-or-replace and
// needs no dedup).
type RuleGroupsNamespaceInput struct {
	WorkspaceID string
	Name        string
	Data        string
	ClientToken string
	Tags        map[string]string
}

// APS is the Amazon Managed Service for Prometheus control-plane surface:
// workspaces and their child resources, managed collectors (scrapers), and
// resource tags.
//
//cloudemu:primary
type APS interface {
	CreateWorkspace(ctx context.Context, in *CreateWorkspaceInput) (*Workspace, error)
	DescribeWorkspace(ctx context.Context, workspaceID string) (*Workspace, error)
	UpdateWorkspaceAlias(ctx context.Context, workspaceID, alias string) error
	DeleteWorkspace(ctx context.Context, workspaceID string) error
	ListWorkspaces(ctx context.Context, alias string, page Page) (workspaces []Workspace, nextToken string, err error)

	CreateLoggingConfiguration(ctx context.Context, workspaceID, logGroupArn string) (*LoggingConfiguration, error)
	DescribeLoggingConfiguration(ctx context.Context, workspaceID string) (*LoggingConfiguration, error)
	UpdateLoggingConfiguration(ctx context.Context, workspaceID, logGroupArn string) (*LoggingConfiguration, error)
	DeleteLoggingConfiguration(ctx context.Context, workspaceID string) error

	CreateRuleGroupsNamespace(ctx context.Context, in *RuleGroupsNamespaceInput) (*RuleGroupsNamespace, error)
	PutRuleGroupsNamespace(ctx context.Context, in *RuleGroupsNamespaceInput) (*RuleGroupsNamespace, error)
	DescribeRuleGroupsNamespace(ctx context.Context, workspaceID, name string) (*RuleGroupsNamespace, error)
	DeleteRuleGroupsNamespace(ctx context.Context, workspaceID, name string) error
	ListRuleGroupsNamespaces(
		ctx context.Context, workspaceID, name string, page Page,
	) (namespaces []RuleGroupsNamespace, nextToken string, err error)

	CreateAlertManagerDefinition(ctx context.Context, workspaceID, data string) (*AlertManagerDefinition, error)
	PutAlertManagerDefinition(ctx context.Context, workspaceID, data string) (*AlertManagerDefinition, error)
	DescribeAlertManagerDefinition(ctx context.Context, workspaceID string) (*AlertManagerDefinition, error)
	DeleteAlertManagerDefinition(ctx context.Context, workspaceID string) error

	CreateQueryLoggingConfiguration(ctx context.Context, in *QueryLoggingConfigurationInput) (*QueryLoggingConfiguration, error)
	DescribeQueryLoggingConfiguration(ctx context.Context, workspaceID string) (*QueryLoggingConfiguration, error)
	UpdateQueryLoggingConfiguration(ctx context.Context, in *QueryLoggingConfigurationInput) (*QueryLoggingConfiguration, error)
	DeleteQueryLoggingConfiguration(ctx context.Context, workspaceID string) error

	DescribeWorkspaceConfiguration(ctx context.Context, workspaceID string) (*WorkspaceConfiguration, error)
	UpdateWorkspaceConfiguration(ctx context.Context, in *UpdateWorkspaceConfigurationInput) (*WorkspaceConfiguration, error)

	PutResourcePolicy(ctx context.Context, in *PutResourcePolicyInput) (*ResourcePolicy, error)
	DescribeResourcePolicy(ctx context.Context, workspaceID string) (*ResourcePolicy, error)
	DeleteResourcePolicy(ctx context.Context, workspaceID, revisionID string) error

	CreateAnomalyDetector(ctx context.Context, in *CreateAnomalyDetectorInput) (*AnomalyDetector, error)
	PutAnomalyDetector(ctx context.Context, in *PutAnomalyDetectorInput) (*AnomalyDetector, error)
	DescribeAnomalyDetector(ctx context.Context, workspaceID, detectorID string) (*AnomalyDetector, error)
	DeleteAnomalyDetector(ctx context.Context, workspaceID, detectorID string) error
	ListAnomalyDetectors(
		ctx context.Context, workspaceID, alias string, page Page,
	) (detectors []AnomalyDetector, nextToken string, err error)

	CreateScraper(ctx context.Context, in *CreateScraperInput) (*Scraper, error)
	DescribeScraper(ctx context.Context, scraperID string) (*Scraper, error)
	UpdateScraper(ctx context.Context, in *UpdateScraperInput) (*Scraper, error)
	DeleteScraper(ctx context.Context, scraperID string) (*Scraper, error)
	ListScrapers(ctx context.Context, filters map[string][]string, page Page) (scrapers []Scraper, nextToken string, err error)
	GetDefaultScraperConfiguration(ctx context.Context) (string, error)

	UpdateScraperLoggingConfiguration(
		ctx context.Context, in *UpdateScraperLoggingConfigurationInput,
	) (*ScraperLoggingConfiguration, error)
	DescribeScraperLoggingConfiguration(ctx context.Context, scraperID string) (*ScraperLoggingConfiguration, error)
	DeleteScraperLoggingConfiguration(ctx context.Context, scraperID string) error

	TagResource(ctx context.Context, resourceArn string, tags map[string]string) error
	UntagResource(ctx context.Context, resourceArn string, tagKeys []string) error
	ListTagsForResource(ctx context.Context, resourceArn string) (map[string]string, error)
}
