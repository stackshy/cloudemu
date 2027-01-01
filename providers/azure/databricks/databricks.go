// Package databricks provides an in-memory mock implementation of Azure
// Databricks workspace management (Microsoft.Databricks/workspaces).
package databricks

import (
	"context"
	"fmt"
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time checks that Mock implements both Databricks interfaces.
var (
	_ driver.Databricks = (*Mock)(nil)
	_ driver.DataPlane  = (*Mock)(nil)
)

const (
	providerNamespace = "Microsoft.Databricks"
	resourceType      = "workspaces"
	defaultSKU        = "standard"

	// urlShardModulo bounds the synthetic regional shard in a workspace URL
	// (adb-{id}.{shard}.azuredatabricks.net), matching Azure's 1-2 digit shard.
	urlShardModulo = 100

	// idRange bounds the numeric ids Databricks gives workspaces and users.
	idRange = 1e16
)

// Mock is an in-memory mock implementation of the Azure Databricks service,
// covering both ARM workspace management and the workspace data plane.
type Mock struct {
	containers.Reporter

	workspaces *memstore.Store[*driver.Workspace]

	// The data plane, keyed by workspace (see workspaceKey). dataPlaneMu is held
	// for reading by its calls and for writing while a workspace is deleted.
	dataPlaneMu sync.RWMutex
	pools       *memstore.Store[*driver.InstancePool]
	clusters    *memstore.Store[*driver.Cluster]
	jobs        *memstore.Store[*driver.Job]
	runs        *memstore.Store[*driver.Run]
	policies    *memstore.Store[*driver.ClusterPolicy]
	libraries   *memstore.Store[[]driver.LibraryStatus]
	permissions *memstore.Store[*driver.ObjectPermissions]
	mergeMu     sync.Mutex // held by every write to libraries and permissions

	secretScopes     *memstore.Store[*secretScope]
	tokens           *memstore.Store[driver.TokenInfo]
	tokenSeq         atomic.Int64
	gitCredentials   *memstore.Store[driver.GitCredential]
	gitCredentialSeq atomic.Int64
	uc               *unityCatalog

	scimMu     sync.Mutex // held by every write to principals
	principals *memstore.Store[*driver.Principal]

	pipelines *memstore.Store[*driver.Pipeline]
	serving   *memstore.Store[*driver.ServingEndpoint]

	filesMu          sync.RWMutex // see rootDir
	workspaceFiles   *memstore.Store[workspaceEntry]
	workspaceFileSeq atomic.Int64
	dbfs             *memstore.Store[dbfsEntry]
	dbfsStreams      *memstore.Store[dbfsStream]
	dbfsHandleSeq    atomic.Int64
	repos            *memstore.Store[driver.Repo]
	repoSeq          atomic.Int64

	warehouses   *memstore.Store[sqlWarehouse]
	warehouseSeq atomic.Int64

	// Extended ARM control-plane resources (issue #209).
	accessConnectors *memstore.Store[*driver.AccessConnector]
	privateEndpoints *memstore.Store[*driver.PrivateEndpointConnection]
	vnetPeerings     *memstore.Store[*driver.VirtualNetworkPeering]

	opts *config.Options

	jobSeq  atomic.Int64
	runSeq  atomic.Int64
	scimSeq atomic.Int64

	// warehouseNameMu keeps a warehouse name check and its write together.
	warehouseNameMu sync.Mutex
}

// New creates a new Databricks mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		workspaces:  memstore.New[*driver.Workspace](),
		pools:       memstore.New[*driver.InstancePool](),
		clusters:    memstore.New[*driver.Cluster](),
		jobs:        memstore.New[*driver.Job](),
		runs:        memstore.New[*driver.Run](),
		policies:    memstore.New[*driver.ClusterPolicy](),
		libraries:   memstore.New[[]driver.LibraryStatus](),
		permissions: memstore.New[*driver.ObjectPermissions](),

		secretScopes:   memstore.New[*secretScope](),
		tokens:         memstore.New[driver.TokenInfo](),
		gitCredentials: memstore.New[driver.GitCredential](),
		workspaceFiles: memstore.New[workspaceEntry](),
		dbfs:           memstore.New[dbfsEntry](),
		dbfsStreams:    memstore.New[dbfsStream](),
		repos:          memstore.New[driver.Repo](),
		warehouses:     memstore.New[sqlWarehouse](),
		uc:             newUnityCatalog(),

		principals: memstore.New[*driver.Principal](),
		pipelines:  memstore.New[*driver.Pipeline](),
		serving:    memstore.New[*driver.ServingEndpoint](),

		accessConnectors: memstore.New[*driver.AccessConnector](),
		privateEndpoints: memstore.New[*driver.PrivateEndpointConnection](),
		vnetPeerings:     memstore.New[*driver.VirtualNetworkPeering](),

		opts: opts,
	}
}

// key uniquely identifies a workspace within the subscription: workspace names
// are unique per resource group.
func key(sub, resourceGroup, name string) string {
	return scope.ARMKey(sub, resourceGroup+"/"+name)
}

// sub is the subscription of the call about the workspace (resourceGroup, name),
// see scope.SubscriptionHolding.
func (m *Mock) sub(ctx context.Context, resourceGroup, name string) string {
	return scope.SubscriptionHolding(ctx, m.workspaces, m.opts.AccountID, resourceGroup+"/"+name)
}

// connectorSub is sub for an access connector.
func (m *Mock) connectorSub(ctx context.Context, resourceGroup, name string) string {
	return scope.SubscriptionHolding(ctx, m.accessConnectors, m.opts.AccountID, resourceGroup+"/"+name)
}

// CreateWorkspace creates a workspace, completing provisioning synchronously.
//
//nolint:gocritic // cfg matches the driver interface signature; copied once on entry.
func (m *Mock) CreateWorkspace(ctx context.Context, cfg driver.WorkspaceConfig) (*driver.Workspace, error) {
	switch {
	case cfg.Name == "":
		return nil, errors.New(errors.InvalidArgument, "workspace name is required")
	case cfg.ResourceGroup == "":
		return nil, errors.New(errors.InvalidArgument, "resource group is required")
	case cfg.Location == "":
		return nil, errors.New(errors.InvalidArgument, "location is required")
	case cfg.ManagedResourceGroupID == "":
		return nil, errors.New(errors.InvalidArgument, "managedResourceGroupId is required")
	}

	sub := cfg.Subscription
	if sub == "" {
		sub = m.sub(ctx, cfg.ResourceGroup, cfg.Name)
	}

	k := key(sub, cfg.ResourceGroup, cfg.Name)

	if existing, ok := m.workspaces.Get(k); ok {
		// ARM PUT is create-or-update: apply the mutable fields (tags, SKU) to
		// a copy and swap it in, preserving the identity fields (ID, workspace
		// ID/URL, created time). Location and managed RG are immutable in real
		// Azure, so they are left untouched.
		updated := *existing
		updated.Tags = copyMap(cfg.Tags)
		updated.SKUName = skuOrDefault(cfg.SKUName)
		updated.SKUTier = cfg.SKUTier
		// ARM PUT replaces the resource: apply the incoming VNet/CMK/network
		// properties so a re-PUT reflects the new desired state.
		updated.WorkspaceExtendedProperties = cfg.WorkspaceExtendedProperties
		m.workspaces.Set(k, &updated)

		return cloneWorkspace(&updated), nil
	}

	wsID := workspaceID(k)
	ws := &driver.Workspace{
		ID:                     idgen.AzureID(sub, cfg.ResourceGroup, providerNamespace, resourceType, cfg.Name),
		Name:                   cfg.Name,
		Subscription:           sub,
		ResourceGroup:          cfg.ResourceGroup,
		Location:               cfg.Location,
		SKUName:                skuOrDefault(cfg.SKUName),
		SKUTier:                cfg.SKUTier,
		ManagedResourceGroupID: cfg.ManagedResourceGroupID,
		WorkspaceID:            wsID,
		WorkspaceURL:           fmt.Sprintf("adb-%s.%d.azuredatabricks.net", wsID, hash(k)%urlShardModulo),
		ProvisioningState:      driver.StateSucceeded,
		Tags:                   copyMap(cfg.Tags),
		CreatedAt:              m.opts.Clock.Now().UTC().Format(time.RFC3339),

		WorkspaceExtendedProperties: cfg.WorkspaceExtendedProperties,
	}

	m.joinRegionalMetastore(ctx, wsID, cfg.Location)
	m.workspaces.Set(k, ws)

	return cloneWorkspace(ws), nil
}

// GetWorkspace returns a workspace by resource group and name.
func (m *Mock) GetWorkspace(ctx context.Context, resourceGroup, name string) (*driver.Workspace, error) {
	ws, ok := m.workspaces.Get(key(m.sub(ctx, resourceGroup, name), resourceGroup, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "workspace %q not found", name)
	}

	return cloneWorkspace(ws), nil
}

// DeleteWorkspace deletes a workspace by resource group and name, with its
// private endpoint connections, its VNet peerings and its data plane.
func (m *Mock) DeleteWorkspace(ctx context.Context, resourceGroup, name string) (err error) {
	sub := m.sub(ctx, resourceGroup, name)
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, "Microsoft.Databricks/workspaces", name)

	if !m.dropWorkspace(key(sub, resourceGroup, name)) {
		return errors.Newf(errors.NotFound, "workspace %q not found", name)
	}

	return nil
}

// Purge deletes every workspace, as DeleteWorkspace does, and
// every access connector created in
// subscription/resourceGroup. It backs the ARM resource-group delete cascade.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	for k, ws := range m.workspaces.All() {
		if (scope.Scope{Subscription: ws.Subscription, ResourceGroup: ws.ResourceGroup}).InResourceGroup(in.Subscription, in.ResourceGroup) {
			m.dropWorkspace(k)
		}
	}

	for k, ac := range m.accessConnectors.All() {
		if (scope.Scope{Subscription: ac.Subscription, ResourceGroup: ac.ResourceGroup}).InResourceGroup(in.Subscription, in.ResourceGroup) {
			m.accessConnectors.Delete(k)
		}
	}

	return nil
}

// UpdateWorkspaceTags replaces a workspace's tags.
func (m *Mock) UpdateWorkspaceTags(ctx context.Context, resourceGroup, name string, tags map[string]string) (*driver.Workspace, error) {
	k := key(m.sub(ctx, resourceGroup, name), resourceGroup, name)

	ws, ok := m.workspaces.Get(k)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "workspace %q not found", name)
	}

	// Mutate a copy and swap it in rather than writing the shared struct in
	// place, so concurrent readers never observe a torn update. A nil tags map
	// leaves the field unchanged (PATCH semantics); an explicit empty map clears.
	updated := *ws
	if tags != nil {
		updated.Tags = copyMap(tags)
	}

	m.workspaces.Set(k, &updated)

	return cloneWorkspace(&updated), nil
}

// ListWorkspacesByResourceGroup lists workspaces in a resource group.
func (m *Mock) ListWorkspacesByResourceGroup(ctx context.Context, resourceGroup string) ([]driver.Workspace, error) {
	out := make([]driver.Workspace, 0)

	for _, ws := range m.workspaces.All() {
		if strings.EqualFold(ws.ResourceGroup, resourceGroup) && scope.Lists(ctx, ws.Subscription) {
			out = append(out, *cloneWorkspace(ws))
		}
	}

	sortWorkspaces(out)

	return out, nil
}

// ListWorkspaces lists all workspaces in the subscription.
func (m *Mock) ListWorkspaces(ctx context.Context) ([]driver.Workspace, error) {
	all := m.workspaces.All()
	out := make([]driver.Workspace, 0, len(all))

	for _, ws := range all {
		if !scope.Lists(ctx, ws.Subscription) {
			continue
		}

		out = append(out, *cloneWorkspace(ws))
	}

	sortWorkspaces(out)

	return out, nil
}

// sortWorkspaces orders workspaces by ARM resource ID so list responses are
// deterministic (map iteration order is random; real ARM list ordering is
// stable). Mirrors the sorted access-connector/peering listings.
func sortWorkspaces(in []driver.Workspace) {
	sort.SliceStable(in, func(i, j int) bool { return in[i].ID < in[j].ID })
}

func skuOrDefault(name string) string {
	if name == "" {
		return defaultSKU
	}

	return name
}

func cloneWorkspace(ws *driver.Workspace) *driver.Workspace {
	clone := *ws
	clone.Tags = copyMap(ws.Tags)

	return &clone
}

func copyMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

// hash returns a deterministic 32-bit FNV hash of s.
func hash(s string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))

	return h.Sum32()
}

// workspaceID derives a deterministic numeric workspace ID from the key.
func workspaceID(k string) string { return numericID(k) }

// numericID derives a deterministic Databricks id from s: a number of up to 16
// digits, which clients read as an int64.
func numericID(s string) string {
	return strconv.FormatUint(uint64(hash(s))*uint64(hash(s+"."))%idRange, 10)
}
