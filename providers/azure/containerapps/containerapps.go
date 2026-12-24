// Package containerapps provides an in-memory mock of Azure Container Apps
// (Microsoft.App): managed environments and the container apps and jobs that run
// inside them.
//
// A managed environment is the isolation boundary a set of container apps share
// (a Log Analytics workspace, a default DNS domain, a static ingress IP). A
// container app runs one revision's worth of containers behind an optional
// ingress; a job runs containers to completion. All are Azure-only ARM
// resources with no cross-cloud portable driver, so their state lives here on a
// provider mock, exactly like Azure user-assigned managed identities. The values
// a discoverer prices on, a container's cpu/memory and the app's
// scale.minReplicas, are preserved verbatim from create so they survive a
// create -> discover round trip.
package containerapps

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

const (
	// providerNamespace is the ARM provider namespace both resource types share.
	providerNamespace = "Microsoft.App"
	// typeEnvironments and typeContainerApps are ARM resource-type segments.
	typeEnvironments  = "managedEnvironments"
	typeContainerApps = "containerApps"

	// domainSuffix is the DNS suffix Azure gives every managed environment.
	domainSuffix = ".azurecontainerapps.io"
	// shortHashLen is how many hex chars of a resource's id hash seed the
	// synthesized domain label, revision suffix and static IP, so those minted
	// values are stable per resource yet distinct between resources.
	shortHashLen = 8

	// Azure server-side defaults a create/update omits, applied so a read-back
	// matches real Azure instead of reporting empty/nil.
	defaultActiveRevMode = "Single" // configuration.activeRevisionsMode
	defaultTransport     = "auto"   // configuration.ingress.transport
	defaultMaxReplicas   = 10       // template.scale.maxReplicas

	// identityNone is the managed-identity type that means "no identity"; it and
	// the empty string both clear a container app's identity block.
	identityNone = "None"
	// emulatorTenantID is the single Azure AD directory every emulated
	// system-assigned identity reports, matching the ACR/managed-identity mocks.
	emulatorTenantID = "11111111-1111-1111-1111-111111111111"
)

// ErrLocationMismatch marks a write that names another location than the one the
// resource was created in.
var ErrLocationMismatch = errors.New("resource exists in another location")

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
	return armID(e.Subscription, e.ResourceGroup, typeEnvironments, e.Name)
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

// Container is one container in a container app's template.
type Container struct {
	Name      string              `json:"name,omitempty"`
	Image     string              `json:"image,omitempty"`
	Env       []EnvVar            `json:"env,omitempty"`
	Resources *ContainerResources `json:"resources,omitempty"`
}

// Scale carries the replica bounds; MinReplicas is a primary cost input.
type Scale struct {
	MinReplicas *int32 `json:"minReplicas,omitempty"`
	MaxReplicas *int32 `json:"maxReplicas,omitempty"`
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

// ListAppSecrets returns the container app's secrets with their values, backing
// the containerApps/{name}/listSecrets action.
func (m *Mock) ListAppSecrets(_ context.Context, sub, rg, name string) ([]AppSecret, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	app, ok := m.apps.Get(key(sub, rg, typeContainerApps, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "container app %q not found", name)
	}

	return slices.Clone(app.Secrets), nil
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
	return armID(a.Subscription, a.ResourceGroup, typeContainerApps, a.Name)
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

// Mock is the in-memory backend for Container Apps.
type Mock struct {
	mu    sync.RWMutex
	clock config.Clock
	envs  *memstore.Store[Environment]
	apps  *memstore.Store[ContainerApp]
	// dapr and storages hold the environments' daprComponents and storages
	// children, keyed by the environment key plus "/" and the child name.
	dapr     *memstore.Store[envChildRecord[DaprComponent]]
	storages *memstore.Store[envChildRecord[EnvStorage]]
	jobs     *memstore.Store[Job]
	// executions holds the jobs' executions, keyed by the job key plus "/" and
	// the execution name.
	executions *memstore.Store[executionRecord]
}

// New creates an empty Container Apps mock. The clock stamps revision createdTime
// values; it falls back to the real clock when opts (or its clock) is nil so the
// mock stays usable standalone (e.g. New(nil) in tests).
func New(opts *config.Options) *Mock {
	clock := config.Clock(config.RealClock{})
	if opts != nil && opts.Clock != nil {
		clock = opts.Clock
	}

	return &Mock{
		clock:      clock,
		envs:       memstore.New[Environment](),
		apps:       memstore.New[ContainerApp](),
		dapr:       memstore.New[envChildRecord[DaprComponent]](),
		storages:   memstore.New[envChildRecord[EnvStorage]](),
		jobs:       memstore.New[Job](),
		executions: memstore.New[executionRecord](),
	}
}

func armID(sub, rg, resourceType, name string) string {
	return "/subscriptions/" + sub +
		"/resourceGroups/" + rg +
		"/providers/" + providerNamespace +
		"/" + resourceType +
		"/" + name
}

// key is the case-insensitive store key shared by both resource types (their
// ARM ids differ by resourceType, so a single key space is unambiguous).
func key(sub, rg, resourceType, name string) string {
	return strings.ToLower(armID(sub, rg, resourceType, name))
}

// shortHash returns the first shortHashLen hex chars of the SHA-256 of s, a
// deterministic seed for minted domain/revision/IP values.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(s)))

	return hex.EncodeToString(sum[:])[:shortHashLen]
}

// CreateOrUpdateEnvironment creates or updates a managed environment. The minted
// DefaultDomain and StaticIP are set only on first create and preserved on
// update. Returns the stored environment and whether it was newly created.
func (m *Mock) CreateOrUpdateEnvironment(
	_ context.Context, sub, rg, name string, in EnvironmentInput,
) (Environment, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.putEnvironmentLocked(sub, rg, name, in)
}

// UpdateEnvironment changes an existing environment. change gets the current
// one and returns the new input; it runs under the lock and must not call back
// into the mock.
func (m *Mock) UpdateEnvironment(
	_ context.Context, sub, rg, name string, change func(Environment) (EnvironmentInput, error),
) (Environment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	env, ok := m.envs.Get(key(sub, rg, typeEnvironments, name))
	if !ok {
		return Environment{}, cerrors.Newf(cerrors.NotFound, "managed environment %q not found", name)
	}

	in, err := change(env)
	if err != nil {
		return Environment{}, err
	}

	env, _, err = m.putEnvironmentLocked(sub, rg, name, in)

	return env, err
}

func (m *Mock) putEnvironmentLocked(sub, rg, name string, in EnvironmentInput) (Environment, bool, error) {
	k := key(sub, rg, typeEnvironments, name)

	env, existed := m.envs.Get(k)
	created := !existed

	if created {
		env = Environment{Subscription: sub, ResourceGroup: rg, Name: name}
		h := shortHash(env.ARMID())
		env.DefaultDomain = strings.ToLower(name) + "-" + h + "." + defaultRegion(in.Location) + domainSuffix
		env.StaticIP = staticIP(h)
		env.Location = in.Location
	} else {
		location, err := keepLocation(rg, name, cmp.Or(env.Location, defaultRegion("")), in.Location)
		if err != nil {
			return Environment{}, false, err
		}

		env.Location = location
	}

	env.Tags = maps.Clone(in.Tags)
	env.AppLogs = cloneAppLogs(in.AppLogs)
	env.PeerMTLS = in.PeerMTLS
	env.PeerEncryption = in.PeerEncryption

	m.envs.Set(k, env)

	return env, created, nil
}

// GetEnvironment returns the environment or a NotFound error.
func (m *Mock) GetEnvironment(_ context.Context, sub, rg, name string) (Environment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	env, ok := m.envs.Get(key(sub, rg, typeEnvironments, name))
	if !ok {
		return Environment{}, cerrors.Newf(cerrors.NotFound, "managed environment %q not found", name)
	}

	return env, nil
}

// DeleteEnvironment removes an environment, reporting whether it existed. An
// environment that still hosts container apps or jobs is FailedPrecondition.
func (m *Mock) DeleteEnvironment(_ context.Context, sub, rg, name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(sub, rg, typeEnvironments, name)
	if err := m.checkEnvironmentUnusedLocked(k); err != nil {
		return false, err
	}

	m.deleteEnvChildrenLocked(k)

	return m.envs.Delete(k), nil
}

// ListEnvironmentsByResourceGroup returns every environment in sub/rg.
func (m *Mock) ListEnvironmentsByResourceGroup(_ context.Context, sub, rg string) ([]Environment, error) {
	return m.filterEnvs(func(e *Environment) bool {
		return strings.EqualFold(e.Subscription, sub) && strings.EqualFold(e.ResourceGroup, rg)
	}), nil
}

// ListEnvironmentsBySubscription returns every environment in sub.
func (m *Mock) ListEnvironmentsBySubscription(_ context.Context, sub string) ([]Environment, error) {
	return m.filterEnvs(func(e *Environment) bool {
		return strings.EqualFold(e.Subscription, sub)
	}), nil
}

// CreateOrUpdateApp creates or updates a container app. Fqdn and
// LatestRevisionName are minted only on first create and preserved on update;
// the fqdn is derived from the referenced environment's default domain. An
// environment that does not exist is NotFound.
func (m *Mock) CreateOrUpdateApp(
	_ context.Context, sub, rg, name string, in *AppInput,
) (ContainerApp, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.putAppLocked(sub, rg, name, in)
}

// UpdateApp changes an existing container app. change gets the current one,
// secret values included, and returns the new input; it runs under the lock and
// must not call back into the mock.
func (m *Mock) UpdateApp(
	_ context.Context, sub, rg, name string, change func(ContainerApp) (*AppInput, error),
) (ContainerApp, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	app, ok := m.apps.Get(key(sub, rg, typeContainerApps, name))
	if !ok {
		return ContainerApp{}, cerrors.Newf(cerrors.NotFound, "container app %q not found", name)
	}

	in, err := change(app)
	if err != nil {
		return ContainerApp{}, err
	}

	app, _, err = m.putAppLocked(sub, rg, name, in)

	return app, err
}

func (m *Mock) putAppLocked(sub, rg, name string, in *AppInput) (ContainerApp, bool, error) {
	k := key(sub, rg, typeContainerApps, name)

	app, existed := m.apps.Get(k)
	created := !existed

	location, err := keepLocation(rg, name, app.Location, in.Location)
	if err != nil {
		return ContainerApp{}, false, err
	}

	if err := m.checkEnvironmentLocked(in.EnvironmentID, location); err != nil {
		return ContainerApp{}, false, err
	}

	if created {
		app = ContainerApp{Subscription: sub, ResourceGroup: rg, Name: name}
	} else {
		// Get returns a value copy but the revision slice shares its backing
		// array; clone it so a validation failure below leaves the stored app
		// untouched (we only Set on success).
		app.Revisions = cloneRevisions(app.Revisions)
	}

	app.Location = location
	app.Tags = maps.Clone(in.Tags)
	app.EnvironmentID = in.EnvironmentID
	app.ActiveRevMode = in.ActiveRevMode
	app.Ingress = cloneIngress(in.Ingress)
	app.Secrets = slices.Clone(in.Secrets)
	app.Template = cloneTemplate(in.Template)
	applyAppDefaults(&app)
	identity := newManagedIdentity("principal/containerApp/"+app.ARMID(), in.IdentityType, in.UserAssignedIDs)
	app.IdentityType, app.PrincipalID, app.TenantID = identity.IdentityType, identity.PrincipalID, identity.TenantID
	app.UserAssignedIdentities = identity.UserAssignedIdentities
	app.Fqdn = m.appFqdnLocked(name, in.EnvironmentID, app.Ingress)

	if err := m.materializeRevisionLocked(&app); err != nil {
		return ContainerApp{}, false, err
	}

	if err := validateTrafficLocked(&app); err != nil {
		return ContainerApp{}, false, err
	}

	m.apps.Set(k, app)

	return app, created, nil
}

// GetApp returns the container app or a NotFound error.
func (m *Mock) GetApp(_ context.Context, sub, rg, name string) (ContainerApp, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	app, ok := m.apps.Get(key(sub, rg, typeContainerApps, name))
	if !ok {
		return ContainerApp{}, cerrors.Newf(cerrors.NotFound, "container app %q not found", name)
	}

	return app, nil
}

// DeleteApp removes a container app, reporting whether it existed.
func (m *Mock) DeleteApp(_ context.Context, sub, rg, name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.apps.Delete(key(sub, rg, typeContainerApps, name)), nil
}

// ListAppsByResourceGroup returns every container app in sub/rg.
func (m *Mock) ListAppsByResourceGroup(_ context.Context, sub, rg string) ([]ContainerApp, error) {
	return m.filterApps(func(a *ContainerApp) bool {
		return strings.EqualFold(a.Subscription, sub) && strings.EqualFold(a.ResourceGroup, rg)
	}), nil
}

// ListAppsBySubscription returns every container app in sub.
func (m *Mock) ListAppsBySubscription(_ context.Context, sub string) ([]ContainerApp, error) {
	return m.filterApps(func(a *ContainerApp) bool {
		return strings.EqualFold(a.Subscription, sub)
	}), nil
}

// DiscoverEnvironments returns every stored environment, for the inventory walk.
func (m *Mock) DiscoverEnvironments(_ context.Context) ([]Environment, error) {
	return m.filterEnvs(func(*Environment) bool { return true }), nil
}

// DiscoverApps returns every stored container app, for the inventory walk.
func (m *Mock) DiscoverApps(_ context.Context) ([]ContainerApp, error) {
	return m.filterApps(func(*ContainerApp) bool { return true }), nil
}

// PurgeResourceGroup deletes every container app, job and environment under
// sub/rg, so a resource-group delete cascades into its Container Apps resources.
// An environment that still hosts apps or jobs of another group stays and is
// reported.
func (m *Mock) PurgeResourceGroup(_ context.Context, sub, rg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	apps := m.apps.All()
	for k := range apps {
		if strings.EqualFold(apps[k].Subscription, sub) && strings.EqualFold(apps[k].ResourceGroup, rg) {
			m.apps.Delete(k)
		}
	}

	jobs := m.jobs.All()
	for k := range jobs {
		if strings.EqualFold(jobs[k].Subscription, sub) && strings.EqualFold(jobs[k].ResourceGroup, rg) {
			m.deleteJobLocked(k)
		}
	}

	var errs []error

	envs := m.envs.All()
	for k := range envs {
		if !strings.EqualFold(envs[k].Subscription, sub) || !strings.EqualFold(envs[k].ResourceGroup, rg) {
			continue
		}

		if err := m.checkEnvironmentUnusedLocked(k); err != nil {
			errs = append(errs, err)
			continue
		}

		m.deleteEnvChildrenLocked(k)
		m.envs.Delete(k)
	}

	return errors.Join(errs...)
}

// checkEnvironmentLocked rejects an environment id that names no environment. A
// location other than the environment's gets the same answer, as in Azure.
// Callers hold m.mu.
func (m *Mock) checkEnvironmentLocked(environmentID, location string) error {
	if environmentID == "" {
		return nil
	}

	if sub, rg, name, ok := parseEnvironmentID(environmentID); ok {
		env, found := m.envs.Get(key(sub, rg, typeEnvironments, name))
		if found && (location == "" || env.Location == "" || defaultRegion(location) == defaultRegion(env.Location)) {
			return nil
		}
	}

	return cerrors.Newf(cerrors.NotFound, "Environment %s was not found.", environmentID)
}

// keepLocation returns the location a write of an existing resource leaves it
// with: the current one, as a resource cannot move. current is empty for a new
// resource. "East US" and "eastus" are the same location.
func keepLocation(rg, name, current, requested string) (string, error) {
	switch {
	case current == "":
		return requested, nil
	case requested == "" || defaultRegion(requested) == defaultRegion(current):
		return current, nil
	}

	return "", errors.Join(ErrLocationMismatch, cerrors.Newf(cerrors.AlreadyExists,
		"The resource '%s' already exists in location '%s' in resource group '%s'. "+
			"A resource with the same name cannot be created in location '%s'. Please select a new resource name.",
		name, current, rg, requested))
}

// checkEnvironmentUnusedLocked rejects deleting an environment that container
// apps or jobs still run in. Callers hold m.mu.
func (m *Mock) checkEnvironmentUnusedLocked(envKey string) error {
	hosted := 0

	uses := func(environmentID string) bool {
		sub, rg, name, ok := parseEnvironmentID(environmentID)

		return ok && key(sub, rg, typeEnvironments, name) == envKey
	}

	apps := m.apps.All()
	for k := range apps {
		if uses(apps[k].EnvironmentID) {
			hosted++
		}
	}

	jobs := m.jobs.All()
	for k := range jobs {
		if uses(jobs[k].EnvironmentID) {
			hosted++
		}
	}

	env, ok := m.envs.Get(envKey)
	if !ok || hosted == 0 {
		return nil
	}

	return cerrors.Newf(cerrors.FailedPrecondition,
		"The specified environment %s cannot be deleted because it still contains %d ContainerApps", env.Name, hosted)
}

// appFqdnLocked derives an app's ingress fqdn from the referenced environment's
// default domain. Returns "" when the app has no ingress. Callers hold m.mu.
func (m *Mock) appFqdnLocked(name, environmentID string, ingress *Ingress) string {
	if ingress == nil {
		return ""
	}

	domain := m.envDomainLocked(environmentID)
	if domain == "" {
		return ""
	}

	return strings.ToLower(name) + "." + domain
}

// envDomainLocked resolves the default domain of the environment an app id
// points at, or "" when the id is unparsable or the environment is absent.
// Callers hold m.mu.
func (m *Mock) envDomainLocked(environmentID string) string {
	sub, rg, name, ok := parseEnvironmentID(environmentID)
	if !ok {
		return ""
	}

	env, ok := m.envs.Get(key(sub, rg, typeEnvironments, name))
	if !ok {
		return ""
	}

	return env.DefaultDomain
}

func (m *Mock) filterEnvs(pred func(*Environment) bool) []Environment {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return filterSorted(m.envs.SortedValues(), pred, func(e *Environment) string { return e.Name })
}

func (m *Mock) filterApps(pred func(*ContainerApp) bool) []ContainerApp {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return filterSorted(m.apps.SortedValues(), pred, func(a *ContainerApp) string { return a.Name })
}

// filterSorted returns the elements of vals matching pred, sorted by the key
// nameOf projects, without copying whole records into the range variable.
func filterSorted[V any](vals []V, pred func(*V) bool, nameOf func(*V) string) []V {
	var out []V

	for i := range vals {
		if pred(&vals[i]) {
			out = append(out, vals[i])
		}
	}

	sort.Slice(out, func(i, j int) bool { return nameOf(&out[i]) < nameOf(&out[j]) })

	return out
}

// parseEnvironmentID extracts sub/rg/name from a managedEnvironments ARM id.
func parseEnvironmentID(id string) (sub, rg, name string, ok bool) {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	sub = segAfter(parts, "subscriptions")
	rg = segAfter(parts, "resourceGroups")
	name = envNameFromParts(parts)

	return sub, rg, name, sub != "" && rg != "" && name != ""
}

// segAfter returns the path segment immediately following the first
// (case-insensitive) match of keyword, or "" when there is none.
func segAfter(parts []string, keyword string) string {
	for i := range parts {
		if strings.EqualFold(parts[i], keyword) && i+1 < len(parts) {
			return parts[i+1]
		}
	}

	return ""
}

// envNameFromParts returns the environment name from a
// .../Microsoft.App/managedEnvironments/{name} path, or "" when absent.
func envNameFromParts(parts []string) string {
	const nameOffset = 2

	for i := range parts {
		if strings.EqualFold(parts[i], providerNamespace) &&
			i+nameOffset < len(parts) && strings.EqualFold(parts[i+1], typeEnvironments) {
			return parts[i+nameOffset]
		}
	}

	return ""
}

func defaultRegion(loc string) string {
	if loc == "" {
		return "eastus"
	}

	return strings.ToLower(strings.ReplaceAll(loc, " ", ""))
}

// staticIP derives a deterministic public-shaped ingress IP from a hash seed, so
// each environment reports a stable, distinct static IP.
func staticIP(h string) string {
	const (
		hexBase   = 16
		bitSize   = 8
		octetLen  = 2
		decBase   = 10
		mod       = 254
		numOctets = 3
	)

	octets := make([]string, 0, numOctets)

	for i := 1; i <= numOctets; i++ {
		b, _ := strconv.ParseUint(h[i*octetLen:i*octetLen+octetLen], hexBase, bitSize)
		octets = append(octets, strconv.FormatUint(b%mod+1, decBase))
	}

	return "20." + strings.Join(octets, ".")
}

// applyAppDefaults fills the Azure server-side defaults a create/update omits, so
// a read-back (GET/LIST/discover) matches real Azure: configuration.
// activeRevisionsMode defaults to Single, an ingress's transport defaults to auto,
// and a template with containers gets scale.maxReplicas 10. Applied before the
// revision is materialized so the defaults are part of the content-addressed
// template and survive a create -> discover round trip. app.Ingress/app.Template
// are already deep-cloned copies, so mutating them here is safe.
func applyAppDefaults(app *ContainerApp) {
	if app.ActiveRevMode == "" {
		app.ActiveRevMode = defaultActiveRevMode
	}

	if app.Ingress != nil && app.Ingress.Transport == "" {
		app.Ingress.Transport = defaultTransport
	}

	if len(app.Template.Containers) == 0 {
		return
	}

	if app.Template.Scale == nil {
		app.Template.Scale = &Scale{}
	}

	if app.Template.Scale.MaxReplicas == nil {
		v := int32(defaultMaxReplicas)
		app.Template.Scale.MaxReplicas = &v
	}
}

// newManagedIdentity builds the managed-identity block of a resource, with the
// read-only values real Azure fills in: a principal id and the tenant id for a
// system-assigned identity, and a principal/client pair per user-assigned one.
// An empty or "None" type means no identity.
func newManagedIdentity(principalSeed, identityType string, userAssigned []string) ManagedIdentity {
	if identityType == "" || strings.EqualFold(identityType, identityNone) {
		return ManagedIdentity{}
	}

	out := ManagedIdentity{IdentityType: identityType}

	if strings.Contains(identityType, "SystemAssigned") {
		out.PrincipalID = idgen.SyntheticGUID(principalSeed)
		out.TenantID = emulatorTenantID
	}

	if strings.Contains(identityType, "UserAssigned") && len(userAssigned) > 0 {
		out.UserAssignedIdentities = make(map[string]UserAssignedIdentity, len(userAssigned))
		for _, id := range userAssigned {
			out.UserAssignedIdentities[id] = UserAssignedIdentity{
				PrincipalID: idgen.SyntheticGUID("uai-principal/" + id),
				ClientID:    idgen.SyntheticGUID("uai-client/" + id),
			}
		}
	}

	return out
}

func cloneAppLogs(in *AppLogsConfiguration) *AppLogsConfiguration {
	if in == nil {
		return nil
	}

	out := *in

	return &out
}

func cloneIngress(in *Ingress) *Ingress {
	if in == nil {
		return nil
	}

	out := *in
	out.Traffic = append([]TrafficWeight(nil), in.Traffic...)

	return &out
}

func cloneTemplate(in Template) Template {
	out := Template{RevisionSuffix: in.RevisionSuffix}

	if in.Scale != nil {
		s := *in.Scale
		out.Scale = &s
	}

	for _, c := range in.Containers {
		cc := Container{Name: c.Name, Image: c.Image}
		cc.Env = append([]EnvVar(nil), c.Env...)

		if c.Resources != nil {
			r := *c.Resources
			cc.Resources = &r
		}

		out.Containers = append(out.Containers, cc)
	}

	return out
}
