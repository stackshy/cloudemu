// Package driver defines the interface and types for the Amazon Managed Grafana
// control-plane API (restJson1). It models Grafana workspaces plus their
// configuration string, authentication (including the SAML configuration),
// license, API keys, service accounts and tokens, user permissions, and
// resource tags.
//
// This is a control-plane-only surface: the emulator never runs a Grafana
// server. A workspace reports ACTIVE as soon as it is created, unless
// config.Options.AsyncSettle asks for the real CREATING window first. The computed fields clients and IaC
// tools read back (the id (g-[0-9a-f]{10}), the derived arn, the endpoint, the
// grafanaVersion, the status and the created timestamp) are minted once at
// create and stored, so repeated DescribeWorkspace/ListWorkspaces reads and a
// later UpdateWorkspace never drift. The nested vpcConfiguration and
// networkAccessControl blocks are carried verbatim as json.RawMessage so a
// round-tripped workspace reflects exactly what the caller sent; the request
// body renames its scalar fields (workspaceName, workspaceDescription, …) to
// the bare names the WorkspaceDescription reports, so those are modeled
// explicitly rather than passed through.
package driver

import (
	"context"
	"encoding/json"
	"time"
)

// Page is the pagination cursor shared by the list operations.
type Page struct {
	NextToken  string
	MaxResults int32
}

// Workspace status values. The transitional ones are only observable when
// config.Options.AsyncSettle is set; otherwise a workspace is always ACTIVE.
const (
	StatusActive          = "ACTIVE"
	StatusCreating        = "CREATING"
	StatusUpdating        = "UPDATING"
	StatusUpgrading       = "UPGRADING"
	StatusVersionUpdating = "VERSION_UPDATING"
	StatusDeleting        = "DELETING"
)

// Account access types.
const (
	AccessCurrentAccount = "CURRENT_ACCOUNT"
	AccessOrganization   = "ORGANIZATION"
)

// Permission types.
const (
	PermissionCustomerManaged = "CUSTOMER_MANAGED"
	PermissionServiceManaged  = "SERVICE_MANAGED"
)

// License types. AWS no longer offers the free trial, but it is still a valid
// enum value.
const (
	LicenseEnterprise          = "ENTERPRISE"
	LicenseEnterpriseFreeTrial = "ENTERPRISE_FREE_TRIAL"
)

// Grafana roles, used by API keys, service accounts and user permissions.
const (
	RoleAdmin  = "ADMIN"
	RoleEditor = "EDITOR"
	RoleViewer = "VIEWER"
)

// IAM Identity Center principal types and permission update actions.
const (
	UserTypeSSOUser  = "SSO_USER"
	UserTypeSSOGroup = "SSO_GROUP"

	ActionAdd    = "ADD"
	ActionRevoke = "REVOKE"
)

// SAML configuration status values reported on a workspace's authentication
// summary. A workspace using only IAM Identity Center reports NOT_CONFIGURED.
const (
	SamlNotConfigured = "NOT_CONFIGURED"
	SamlConfigured    = "CONFIGURED"
)

// Authentication provider values.
const (
	AuthAWSSSO = "AWS_SSO"
	AuthSAML   = "SAML"
)

// Workspace is an Amazon Managed Grafana workspace. ID, Arn, Endpoint,
// GrafanaVersion, Status and Created are computed once at create and never
// regenerated, so repeated reads never drift; Modified is bumped on every
// mutation. VpcConfiguration and NetworkAccessControl carry the request body's
// nested blocks verbatim.
type Workspace struct {
	ID                       string
	Arn                      string
	Name                     string
	Description              string
	Status                   string
	Endpoint                 string
	GrafanaVersion           string
	Created                  time.Time
	Modified                 time.Time
	AccountAccessType        string
	PermissionType           string
	AuthenticationProviders  []string
	SamlConfigurationStatus  string
	SamlConfiguration        *SamlConfiguration `json:",omitempty"`
	LicenseType              string             `json:",omitempty"`
	GrafanaToken             string             `json:",omitempty"`
	DataSources              []string
	NotificationDestinations []string
	OrganizationalUnits      []string
	OrganizationRoleName     string
	WorkspaceRoleArn         string
	StackSetName             string
	Configuration            string
	VpcConfiguration         json.RawMessage `json:",omitempty"`
	NetworkAccessControl     json.RawMessage `json:",omitempty"`
	Tags                     map[string]string
}

// CreateWorkspaceInput is the input to CreateWorkspace. Its JSON tags match the
// CreateWorkspace request body exactly, so the server unmarshals the request
// into it directly; the workspace-prefixed fields (workspaceName, …) map to the
// bare names the WorkspaceDescription reports.
type CreateWorkspaceInput struct {
	AccountAccessType        string            `json:"accountAccessType"`
	AuthenticationProviders  []string          `json:"authenticationProviders"`
	ClientToken              string            `json:"clientToken"`
	Configuration            string            `json:"configuration"`
	GrafanaVersion           string            `json:"grafanaVersion"`
	NetworkAccessControl     json.RawMessage   `json:"networkAccessControl"`
	OrganizationRoleName     string            `json:"organizationRoleName"`
	PermissionType           string            `json:"permissionType"`
	StackSetName             string            `json:"stackSetName"`
	Tags                     map[string]string `json:"tags"`
	VpcConfiguration         json.RawMessage   `json:"vpcConfiguration"`
	DataSources              []string          `json:"workspaceDataSources"`
	Description              string            `json:"workspaceDescription"`
	Name                     string            `json:"workspaceName"`
	NotificationDestinations []string          `json:"workspaceNotificationDestinations"`
	OrganizationalUnits      []string          `json:"workspaceOrganizationalUnits"`
	RoleArn                  string            `json:"workspaceRoleArn"`
}

// UpdateWorkspaceInput is the input to UpdateWorkspace. Pointer and raw fields
// distinguish "present" from "absent" so an omitted optional parameter leaves
// the stored value unchanged, matching UpdateWorkspace's merge semantics. Its
// JSON tags match the request body, so the server unmarshals into it directly
// and then sets ID from the URI.
type UpdateWorkspaceInput struct {
	ID                               string          `json:"-"`
	AccountAccessType                *string         `json:"accountAccessType"`
	NetworkAccessControl             json.RawMessage `json:"networkAccessControl"`
	OrganizationRoleName             *string         `json:"organizationRoleName"`
	PermissionType                   *string         `json:"permissionType"`
	RemoveNetworkAccessConfiguration bool            `json:"removeNetworkAccessConfiguration"`
	RemoveVpcConfiguration           bool            `json:"removeVpcConfiguration"`
	StackSetName                     *string         `json:"stackSetName"`
	VpcConfiguration                 json.RawMessage `json:"vpcConfiguration"`
	DataSources                      *[]string       `json:"workspaceDataSources"`
	Description                      *string         `json:"workspaceDescription"`
	Name                             *string         `json:"workspaceName"`
	NotificationDestinations         *[]string       `json:"workspaceNotificationDestinations"`
	OrganizationalUnits              *[]string       `json:"workspaceOrganizationalUnits"`
	RoleArn                          *string         `json:"workspaceRoleArn"`
}

// UpdateConfigurationInput is the input to UpdateWorkspaceConfiguration. A nil
// GrafanaVersion keeps the workspace's current version.
type UpdateConfigurationInput struct {
	ID             string
	Configuration  string
	GrafanaVersion *string
}

// UpdateAuthenticationInput is the input to UpdateWorkspaceAuthentication. A
// nil SamlConfiguration keeps the configuration the workspace already has.
type UpdateAuthenticationInput struct {
	ID                      string             `json:"-"`
	AuthenticationProviders []string           `json:"authenticationProviders"`
	SamlConfiguration       *SamlConfiguration `json:"samlConfiguration"`
}

// SamlConfiguration is a workspace's SAML setup, in its request and response
// wire shape.
type SamlConfiguration struct {
	IdpMetadata           IdpMetadata         `json:"idpMetadata"`
	AssertionAttributes   AssertionAttributes `json:"assertionAttributes"`
	RoleValues            RoleValues          `json:"roleValues"`
	AllowedOrganizations  []string            `json:"allowedOrganizations,omitempty"`
	LoginValidityDuration int32               `json:"loginValidityDuration,omitempty"` // minutes
}

// IdpMetadata is a union: exactly one of URL and XML is set.
type IdpMetadata struct {
	URL string `json:"url,omitempty"`
	XML string `json:"xml,omitempty"`
}

// AssertionAttributes names the SAML assertion attributes that carry each piece
// of user information.
type AssertionAttributes struct {
	Email  string `json:"email,omitempty"`
	Groups string `json:"groups,omitempty"`
	Login  string `json:"login,omitempty"`
	Name   string `json:"name,omitempty"`
	Org    string `json:"org,omitempty"`
	Role   string `json:"role,omitempty"`
}

// RoleValues lists the assertion role values granted the Admin and Editor roles.
type RoleValues struct {
	Admin  []string `json:"admin,omitempty"`
	Editor []string `json:"editor,omitempty"`
}

// AssociateLicenseInput is the input to AssociateLicense. GrafanaToken links the
// account to a Grafana Labs account and is optional.
type AssociateLicenseInput struct {
	WorkspaceID  string
	LicenseType  string
	GrafanaToken string
}

// CreateAPIKeyInput is the input to CreateWorkspaceAPIKey.
type CreateAPIKeyInput struct {
	WorkspaceID   string `json:"-"`
	Name          string `json:"keyName"`
	Role          string `json:"keyRole"`
	SecondsToLive int32  `json:"secondsToLive"`
}

// CreateServiceAccountInput is the input to CreateWorkspaceServiceAccount.
type CreateServiceAccountInput struct {
	WorkspaceID string `json:"-"`
	Name        string `json:"name"`
	Role        string `json:"grafanaRole"`
}

// ServiceAccount is a workspace service account.
type ServiceAccount struct {
	ID       string
	Name     string
	Role     string
	Disabled bool
}

// CreateServiceAccountTokenInput is the input to
// CreateWorkspaceServiceAccountToken.
type CreateServiceAccountTokenInput struct {
	WorkspaceID      string `json:"-"`
	ServiceAccountID string `json:"-"`
	Name             string `json:"name"`
	SecondsToLive    int32  `json:"secondsToLive"`
}

// ServiceAccountToken describes a service account token. It never carries the
// secret key, which only CreateWorkspaceServiceAccountToken returns.
type ServiceAccountToken struct {
	ID               string
	ServiceAccountID string
	Name             string
	CreatedAt        time.Time
	ExpiresAt        time.Time
}

// User is an IAM Identity Center user or group.
type User struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// UpdateInstruction adds a role to, or revokes it from, a list of users.
type UpdateInstruction struct {
	Action string `json:"action"`
	Role   string `json:"role"`
	Users  []User `json:"users"`
}

// PermissionEntry is the role a user or group holds in a workspace.
type PermissionEntry struct {
	User User   `json:"user"`
	Role string `json:"role"`
}

// ListPermissionsInput is the input to ListPermissions. Empty filters match
// everything.
type ListPermissionsInput struct {
	WorkspaceID string
	UserType    string
	UserID      string
	GroupID     string
	Page        Page
}

// Grafana is the Amazon Managed Grafana control-plane surface: workspaces, their
// configuration, authentication and license, the API keys, service accounts and
// permissions inside them, and resource tags.
//
//cloudemu:primary
type Grafana interface {
	CreateWorkspace(ctx context.Context, in *CreateWorkspaceInput) (*Workspace, error)
	DescribeWorkspace(ctx context.Context, id string) (*Workspace, error)
	UpdateWorkspace(ctx context.Context, in *UpdateWorkspaceInput) (*Workspace, error)
	DeleteWorkspace(ctx context.Context, id string) (*Workspace, error)
	ListWorkspaces(ctx context.Context, page Page) (workspaces []Workspace, nextToken string, err error)

	UpdateWorkspaceConfiguration(ctx context.Context, in *UpdateConfigurationInput) error
	DescribeWorkspaceConfiguration(ctx context.Context, id string) (configuration, grafanaVersion string, err error)

	UpdateWorkspaceAuthentication(ctx context.Context, in *UpdateAuthenticationInput) (*Workspace, error)
	DescribeWorkspaceAuthentication(ctx context.Context, id string) (*Workspace, error)

	// ListVersions lists the versions to create, or to upgrade a given workspace to.
	ListVersions(ctx context.Context, workspaceID string, page Page) (versions []string, nextToken string, err error)

	AssociateLicense(ctx context.Context, in *AssociateLicenseInput) (*Workspace, error)
	DisassociateLicense(ctx context.Context, workspaceID, licenseType string) (*Workspace, error)

	// CreateWorkspaceAPIKey returns the secret key, which cannot be read back.
	CreateWorkspaceAPIKey(ctx context.Context, in *CreateAPIKeyInput) (key string, err error)
	DeleteWorkspaceAPIKey(ctx context.Context, workspaceID, keyName string) error

	CreateWorkspaceServiceAccount(ctx context.Context, in *CreateServiceAccountInput) (*ServiceAccount, error)
	DeleteWorkspaceServiceAccount(ctx context.Context, workspaceID, serviceAccountID string) error
	ListWorkspaceServiceAccounts(ctx context.Context, workspaceID string, page Page) (
		accounts []ServiceAccount, nextToken string, err error)

	// CreateWorkspaceServiceAccountToken returns the secret key, which cannot be read back.
	CreateWorkspaceServiceAccountToken(ctx context.Context, in *CreateServiceAccountTokenInput) (
		token *ServiceAccountToken, key string, err error)
	DeleteWorkspaceServiceAccountToken(ctx context.Context, workspaceID, serviceAccountID, tokenID string) error
	ListWorkspaceServiceAccountTokens(ctx context.Context, workspaceID, serviceAccountID string, page Page) (
		tokens []ServiceAccountToken, nextToken string, err error)

	UpdatePermissions(ctx context.Context, workspaceID string, batch []UpdateInstruction) error
	ListPermissions(ctx context.Context, in *ListPermissionsInput) (entries []PermissionEntry, nextToken string, err error)

	TagResource(ctx context.Context, resourceArn string, tags map[string]string) error
	UntagResource(ctx context.Context, resourceArn string, tagKeys []string) error
	ListTagsForResource(ctx context.Context, resourceArn string) (map[string]string, error)
}
