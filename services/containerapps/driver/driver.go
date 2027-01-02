// Package driver holds the types of Azure Container Apps (Microsoft.App)
// implementations: managed environments and their children, container apps and
// their revisions, jobs and their executions, and the inputs that write them. It
// is an Azure-only service, so it has a single provider implementation.
package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

const (
	// ProviderNamespace is the ARM provider namespace both resource types share.
	ProviderNamespace = "Microsoft.App"
	// TypeEnvironments and TypeContainerApps are ARM resource-type segments.
	TypeEnvironments  = "managedEnvironments"
	TypeContainerApps = "containerApps"
)

// ErrLocationMismatch marks a write that names another location than the one the
// resource was created in.
var ErrLocationMismatch = errors.New("resource exists in another location")

// ContainerApps manages the environments and the apps.
//
//cloudemu:primary
type ContainerApps interface {
	EnvironmentChildren
	Revisions
	Jobs

	// CreateOrUpdateEnvironment creates or updates a managed environment. The minted
	// DefaultDomain and StaticIP are set only on first create and preserved on
	// update. Returns the stored environment and whether it was newly created.
	CreateOrUpdateEnvironment(
		ctx context.Context, sub, rg, name string, in EnvironmentInput,
	) (Environment, bool, error)
	// UpdateEnvironment changes an existing environment. change gets the current
	// one and returns the new input; it runs under the lock and must not call back
	// into the mock.
	UpdateEnvironment(
		ctx context.Context, sub, rg, name string,
		change func(Environment) (EnvironmentInput, error),
	) (Environment, error)
	// GetEnvironment returns the environment or a NotFound error.
	GetEnvironment(ctx context.Context, sub, rg, name string) (Environment, error)
	// DeleteEnvironment removes an environment, reporting whether it existed. An
	// environment that still hosts container apps or jobs is FailedPrecondition.
	DeleteEnvironment(ctx context.Context, sub, rg, name string) (bool, error)
	// ListEnvironmentsByResourceGroup returns every environment in sub/rg.
	ListEnvironmentsByResourceGroup(ctx context.Context, sub, rg string) ([]Environment, error)
	// ListEnvironmentsBySubscription returns every environment in sub.
	ListEnvironmentsBySubscription(ctx context.Context, sub string) ([]Environment, error)
	// CreateOrUpdateApp creates or updates a container app. Fqdn and
	// LatestRevisionName are minted only on first create and preserved on update;
	// the fqdn is derived from the referenced environment's default domain. An
	// environment that does not exist is NotFound.
	CreateOrUpdateApp(
		ctx context.Context, sub, rg, name string, in *AppInput,
	) (ContainerApp, bool, error)
	// UpdateApp changes an existing container app. change gets the current one,
	// secret values included, and returns the new input; it runs under the lock and
	// must not call back into the mock.
	UpdateApp(
		ctx context.Context, sub, rg, name string,
		change func(ContainerApp) (*AppInput, error),
	) (ContainerApp, error)
	// GetApp returns the container app or a NotFound error.
	GetApp(ctx context.Context, sub, rg, name string) (ContainerApp, error)
	// DeleteApp removes a container app, reporting whether it existed.
	DeleteApp(ctx context.Context, sub, rg, name string) (bool, error)
	// ListAppsByResourceGroup returns every container app in sub/rg.
	ListAppsByResourceGroup(ctx context.Context, sub, rg string) ([]ContainerApp, error)
	// ListAppsBySubscription returns every container app in sub.
	ListAppsBySubscription(ctx context.Context, sub string) ([]ContainerApp, error)
	// ListAppSecrets returns the container app's secrets with their values, backing
	// the containerApps/{name}/listSecrets action.
	ListAppSecrets(ctx context.Context, sub, rg, name string) ([]AppSecret, error)
}

// AppLogsConfiguration mirrors the managed environment's log-export setting.
type AppLogsConfiguration struct {
	Destination string `json:"destination,omitempty"`
}

// Environment is a stored managed environment. Subscription/ResourceGroup/Name
// preserve the caller's casing; DefaultDomain and StaticIP are minted once at
// create and preserved across updates so a captured fqdn stays valid.
type Environment struct {
	Subscription  string                `json:"subscription"`
	ResourceGroup string                `json:"resourceGroup"`
	Name          string                `json:"name"`
	Location      string                `json:"location"`
	Tags          map[string]string     `json:"tags,omitempty"`
	AppLogs       *AppLogsConfiguration `json:"appLogs,omitempty"`
	DefaultDomain string                `json:"defaultDomain"`
	StaticIP      string                `json:"staticIp"`
	// PeerMTLS and PeerEncryption secure the traffic between the environment's apps.
	PeerMTLS       bool `json:"peerMtls,omitempty"`
	PeerEncryption bool `json:"peerEncryption,omitempty"`
}

// DomainVerificationID is the value Azure asks for in a TXT record to prove who
// owns a custom domain. Every environment of a subscription has the same one.
func (e *Environment) DomainVerificationID() string {
	sum := sha256.Sum256([]byte("domain-verification/" + strings.ToLower(e.Subscription)))

	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// ARMID returns the fully-qualified ARM id for the environment.
func (e *Environment) ARMID() string {
	return ARMID(e.Subscription, e.ResourceGroup, TypeEnvironments, e.Name)
}

// EnvVar is a container environment variable.
type EnvVar struct {
	Name      string `json:"name"`
	Value     string `json:"value,omitempty"`
	SecretRef string `json:"secretRef,omitempty"`
}

// ContainerResources carries the vCPU/memory a discoverer prices a container on.
type ContainerResources struct {
	CPU    float64 `json:"cpu,omitempty"`
	Memory string  `json:"memory,omitempty"`
}

// Container is one container in a container app's template. Probes are kept as
// sent; a JobContainer has its own.
type Container struct {
	Name      string              `json:"name,omitempty"`
	Image     string              `json:"image,omitempty"`
	Env       []EnvVar            `json:"env,omitempty"`
	Resources *ContainerResources `json:"resources,omitempty"`
	Probes    json.RawMessage     `json:"probes,omitempty"`
}

// Scale carries the replica bounds; MinReplicas is a primary cost input. Rules
// are kept as sent.
type Scale struct {
	MinReplicas *int32          `json:"minReplicas,omitempty"`
	MaxReplicas *int32          `json:"maxReplicas,omitempty"`
	Rules       json.RawMessage `json:"rules,omitempty"`
}

// Template is the versioned application definition of a container app.
type Template struct {
	Containers     []Container `json:"containers,omitempty"`
	Scale          *Scale      `json:"scale,omitempty"`
	RevisionSuffix string      `json:"revisionSuffix,omitempty"`
}

// Ingress is the app's inbound configuration. Fqdn is synthesized on create.
// Traffic splits inbound requests across the app's revisions.
type Ingress struct {
	External      bool            `json:"external,omitempty"`
	TargetPort    int32           `json:"targetPort,omitempty"`
	Transport     string          `json:"transport,omitempty"`
	AllowInsecure bool            `json:"allowInsecure,omitempty"`
	Traffic       []TrafficWeight `json:"traffic,omitempty"`
}

// ManagedIdentity is the managed-identity block of a resource, with the values
// Azure fills in.
type ManagedIdentity struct {
	IdentityType           string                          `json:"identityType,omitempty"`
	PrincipalID            string                          `json:"principalId,omitempty"`
	TenantID               string                          `json:"tenantId,omitempty"`
	UserAssignedIdentities map[string]UserAssignedIdentity `json:"userAssignedIdentities,omitempty"`
}

// UserAssignedIdentity is the principal/client pair Azure synthesizes for one
// user-assigned managed identity attached to a container app.
type UserAssignedIdentity struct {
	PrincipalID string `json:"principalId"`
	ClientID    string `json:"clientId"`
}

// ContainerApp is a stored container app. Fqdn and LatestRevisionName are minted
// once at create and preserved across updates. Revisions is the app's revision
// history: a new entry is materialized every time the template changes.
// IdentityType/PrincipalID/TenantID/UserAssignedIdentities carry the app's
// managed-identity block, synthesized on write so a create -> read round trip
// matches real Azure.
type ContainerApp struct {
	Subscription           string                          `json:"subscription"`
	ResourceGroup          string                          `json:"resourceGroup"`
	Name                   string                          `json:"name"`
	Location               string                          `json:"location"`
	Tags                   map[string]string               `json:"tags,omitempty"`
	EnvironmentID          string                          `json:"environmentId,omitempty"`
	ActiveRevMode          string                          `json:"activeRevisionsMode,omitempty"`
	Ingress                *Ingress                        `json:"ingress,omitempty"`
	Secrets                []AppSecret                     `json:"secrets,omitempty"`
	Template               Template                        `json:"template"`
	Fqdn                   string                          `json:"fqdn,omitempty"`
	LatestRevisionName     string                          `json:"latestRevisionName"`
	Revisions              []Revision                      `json:"revisions,omitempty"`
	IdentityType           string                          `json:"identityType,omitempty"`
	PrincipalID            string                          `json:"principalId,omitempty"`
	TenantID               string                          `json:"tenantId,omitempty"`
	UserAssignedIdentities map[string]UserAssignedIdentity `json:"userAssignedIdentities,omitempty"`
}

// AppSecret is one configuration.secrets entry: an inline Value, or a Key Vault
// reference (KeyVaultURL read with Identity). Real Azure returns values only
// from the listSecrets action, never on a GET.
type AppSecret struct {
	Name        string `json:"name"`
	Value       string `json:"value,omitempty"`
	Identity    string `json:"identity,omitempty"`
	KeyVaultURL string `json:"keyVaultUrl,omitempty"`
}

// Identity returns the app's managed-identity block.
func (a *ContainerApp) Identity() ManagedIdentity {
	return ManagedIdentity{
		IdentityType: a.IdentityType, PrincipalID: a.PrincipalID, TenantID: a.TenantID,
		UserAssignedIdentities: a.UserAssignedIdentities,
	}
}

// ARMID returns the fully-qualified ARM id for the container app.
func (a *ContainerApp) ARMID() string {
	return ARMID(a.Subscription, a.ResourceGroup, TypeContainerApps, a.Name)
}

// EnvironmentInput carries the mutable fields of an environment create/update.
type EnvironmentInput struct {
	Location       string
	Tags           map[string]string
	AppLogs        *AppLogsConfiguration
	PeerMTLS       bool
	PeerEncryption bool
}

// AppInput carries the mutable fields of a container-app create/update.
// IdentityType is the requested managed-identity type ("SystemAssigned",
// "UserAssigned", "SystemAssigned,UserAssigned", "None" or ""); UserAssignedIDs
// are the ARM ids of the user-assigned identities to attach.
type AppInput struct {
	Location        string
	Tags            map[string]string
	EnvironmentID   string
	ActiveRevMode   string
	Ingress         *Ingress
	Secrets         []AppSecret
	Template        Template
	IdentityType    string
	UserAssignedIDs []string
}

func ARMID(sub, rg, resourceType, name string) string {
	return "/subscriptions/" + sub +
		"/resourceGroups/" + rg +
		"/providers/" + ProviderNamespace +
		"/" + resourceType +
		"/" + name
}
