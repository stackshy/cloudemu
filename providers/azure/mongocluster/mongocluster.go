// Package mongocluster provides an in-memory mock of Azure Cosmos DB for MongoDB
// (vCore), the Microsoft.DocumentDB/mongoClusters ARM control plane only. It
// manages the mongo-cluster lifecycle (create/update/get/delete/list) plus the
// listConnectionStrings POST action and the cluster's firewall rules. The MongoDB
// data plane (a running mongod endpoint, wire-protocol traffic), private
// endpoints and geo-replica (replica) linking are out of scope.
//
// This is distinct from the Cosmos DB core service (Microsoft.DocumentDB/
// databaseAccounts) served by the cosmosdb service: mongoClusters is a separate
// resource type under the same Microsoft.DocumentDB namespace, the Cosmos DB for
// MongoDB (vCore) offering.
//
// The resource carries computed, service-minted fields that MUST stay stable for
// the lifetime of the resource so infrastructure-as-code tools (Terraform's
// azurerm_mongo_cluster) see no drift on re-plan:
//   - provisioningState ("Succeeded") and clusterStatus ("Ready").
//   - the connection string, minted once at create as a deterministic
//     "mongodb+srv://<user>:<password>@<name>.mongocluster.cosmos.azure.com/..."
//     template and stable across every get / patch / listConnectionStrings.
//
// The administrator password is write-only: it is accepted on create/update but
// never echoed on a GET, mirroring real Azure. The connection string embeds a
// literal "<password>" placeholder, not the secret, so no secret ever leaves the
// backend.
//
// Every computed field is derived deterministically from the resource identity,
// so the same resource always reports the same values, across gets, patches,
// listConnectionStrings and a snapshot/restore.
package mongocluster

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/mongocluster/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	// stateSucceeded is the terminal provisioning state a synchronous ARM PUT
	// reaches immediately.
	stateSucceeded = "Succeeded"
	// statusReady is the terminal clusterStatus real Azure reports for a
	// provisioned mongo cluster.
	statusReady = "Ready"
	// hostNameSuffix is the fixed tail of every mongo-cluster endpoint; real Azure
	// emits "<name>.mongocluster.cosmos.azure.com".
	hostNameSuffix = "mongocluster.cosmos.azure.com"
	// defaultServerVersion is the MongoDB server version a fresh cluster reports
	// when the request omits one.
	defaultServerVersion = "7.0"
	// defaultCreateMode is the createMode real Azure defaults to.
	defaultCreateMode = "Default"
	// defaultPublicNetworkAccess is the publicNetworkAccess default.
	defaultPublicNetworkAccess = "Enabled"
	// haDisabled is the default highAvailability targetMode (no HA).
	haDisabled = "Disabled"
	// connStringOptions is the fixed query-string tail real Azure appends to the
	// default connection string.
	connStringOptions = "?tls=true&authMechanism=SCRAM-SHA-256&retrywrites=false&maxIdleTimeMS=120000"
)

// Mock is the in-memory backend for mongo clusters.
type Mock struct {
	containers.Reporter

	mu       sync.RWMutex
	clusters *memstore.Store[*driver.Cluster]
	// firewall holds every cluster's firewall rules, keyed by firewallKey.
	firewall map[string]driver.FirewallRule
}

// New creates an empty mongo-cluster mock.
func New(_ *config.Options) *Mock {
	return &Mock{clusters: memstore.New[*driver.Cluster](), firewall: make(map[string]driver.FirewallRule)}
}

// clusterKey is the case-insensitive store key for a cluster.
func clusterKey(sub, rg, name string) string {
	return strings.ToLower(idgen.AzureID(sub, rg, driver.ProviderNamespace, driver.ClusterType, name))
}

// CreateOrUpdateCluster creates a new cluster or updates an existing one. The
// computed fields (provisioningState, clusterStatus, connectionString) are minted
// once at create and preserved across updates. Location is immutable in real Azure
// and is preserved on update. It returns the stored cluster and whether it was
// newly created.
func (m *Mock) CreateOrUpdateCluster(
	_ context.Context, sub, rg, name, location string, in *driver.ClusterInput,
) (driver.Cluster, bool, error) {
	if err := validateCluster(sub, rg, name, location); err != nil {
		return driver.Cluster{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := clusterKey(sub, rg, name)

	existing, existed := m.clusters.Get(k)

	// A PointInTimeRestore copies an existing cluster, so a source that is not
	// here is a NotFound and nothing is created (#2564). An existing target is
	// left alone: repeating a successful request must keep working, even after
	// the source has been deleted.
	if !existed {
		if err := m.requireRestoreSource(sub, in); err != nil {
			return driver.Cluster{}, false, err
		}
	}
	created := !existed

	var c driver.Cluster
	if existed {
		c = *existing
	} else {
		c = newCluster(sub, rg, name, location)
	}

	applyClusterInput(&c, in)

	m.clusters.Set(k, &c)

	return cloneCluster(&c), created, nil
}

// newCluster seeds a fresh cluster with its immutable identity and its computed,
// stable fields.
func newCluster(sub, rg, name, location string) driver.Cluster {
	return driver.Cluster{
		Subscription:        sub,
		ResourceGroup:       rg,
		Name:                name,
		Location:            location,
		ServerVersion:       defaultServerVersion,
		CreateMode:          defaultCreateMode,
		PublicNetworkAccess: defaultPublicNetworkAccess,
		HighAvailability:    &driver.HighAvailability{TargetMode: haDisabled},
		ProvisioningState:   stateSucceeded,
		ClusterStatus:       statusReady,
	}
}

// GetCluster returns the cluster, or a NotFound error.
func (m *Mock) GetCluster(_ context.Context, sub, rg, name string) (driver.Cluster, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	c, ok := m.clusters.Get(clusterKey(sub, rg, name))
	if !ok {
		return driver.Cluster{}, cerrors.Newf(cerrors.NotFound, "mongo cluster %q not found", name)
	}

	return cloneCluster(c), nil
}

// DeleteCluster removes the cluster, reporting whether it existed.
func (m *Mock) DeleteCluster(ctx context.Context, sub, rg, name string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.DocumentDB/mongoClusters", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	k := clusterKey(sub, rg, name)
	m.dropClusterRules(k)

	return m.clusters.Delete(k), nil
}

// ListClustersByResourceGroup returns every cluster in the group, sorted by name.
func (m *Mock) ListClustersByResourceGroup(_ context.Context, sub, rg string) ([]driver.Cluster, error) {
	return m.filterClusters(func(c *driver.Cluster) bool {
		return strings.EqualFold(c.Subscription, sub) && strings.EqualFold(c.ResourceGroup, rg)
	}), nil
}

// ListClustersBySubscription returns every cluster in the subscription, sorted by
// name.
func (m *Mock) ListClustersBySubscription(_ context.Context, sub string) ([]driver.Cluster, error) {
	return m.filterClusters(func(c *driver.Cluster) bool {
		return strings.EqualFold(c.Subscription, sub)
	}), nil
}

// ListConnectionStrings returns the cluster's connection strings, the stable,
// minted default string. It errors with NotFound if the cluster is absent. The
// returned strings embed a literal "<password>" placeholder, never the secret.
func (m *Mock) ListConnectionStrings(_ context.Context, sub, rg, name string) ([]driver.ConnectionStringEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	c, ok := m.clusters.Get(clusterKey(sub, rg, name))
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "mongo cluster %q not found", name)
	}

	return []driver.ConnectionStringEntry{{
		Name:             "default",
		ConnectionString: c.ConnectionString,
		Description:      "default connection string",
	}}, nil
}

// DiscoverClusters returns every stored cluster, for the inventory walk.
func (m *Mock) DiscoverClusters(_ context.Context) ([]driver.Cluster, error) {
	return m.filterClusters(func(*driver.Cluster) bool { return true }), nil
}

// Purge deletes every cluster under sub/rg, so a resource-group
// delete cascades into its mongo clusters.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, c := range m.clusters.All() {
		if strings.EqualFold(c.Subscription, in.Subscription) && strings.EqualFold(c.ResourceGroup, in.ResourceGroup) {
			m.dropClusterRules(k)
			m.clusters.Delete(k)
		}
	}

	return nil
}

// filterClusters returns the clusters matching pred, sorted by name.
func (m *Mock) filterClusters(pred func(*driver.Cluster) bool) []driver.Cluster {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []driver.Cluster

	for _, c := range m.clusters.All() {
		if pred(c) {
			out = append(out, cloneCluster(c))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// applyClusterInput overlays the mutable request fields onto c, leaving the
// immutable location untouched. A nil pointer/slice means "not supplied": the
// stored value is preserved, so a PATCH merges only what it names. The connection
// string is (re)minted only when it is still empty (i.e. once, at create) so it
// stays stable across every later update.
func applyClusterInput(c *driver.Cluster, in *driver.ClusterInput) {
	if in.Tags != nil {
		c.Tags = maps.Clone(in.Tags)
	}

	if in.PreviewFeatures != nil {
		c.PreviewFeatures = slices.Clone(in.PreviewFeatures)
	}

	applyClusterScalars(c, in)
	applyClusterBlocks(c, in)

	if c.ConnectionString == "" {
		c.ConnectionString = connectionString(c.Name)
	}
}

// applyClusterScalars overlays the string-valued properties. Each is skipped when
// nil or empty, so a PATCH that omits it preserves the stored value.
func applyClusterScalars(c *driver.Cluster, in *driver.ClusterInput) {
	if in.AdministratorUserName != nil && *in.AdministratorUserName != "" {
		c.AdministratorUserName = *in.AdministratorUserName
	}

	if in.ServerVersion != nil && *in.ServerVersion != "" {
		c.ServerVersion = *in.ServerVersion
	}

	if in.CreateMode != nil && *in.CreateMode != "" {
		c.CreateMode = *in.CreateMode
	}

	if in.PublicNetworkAccess != nil && *in.PublicNetworkAccess != "" {
		c.PublicNetworkAccess = *in.PublicNetworkAccess
	}
}

// applyClusterBlocks overlays the nested compute/storage/sharding/highAvailability
// blocks, deep-copying each so callers never alias the backing store.
func applyClusterBlocks(c *driver.Cluster, in *driver.ClusterInput) {
	if in.Compute != nil {
		c.Compute = &driver.Compute{Tier: in.Compute.Tier}
	}

	if in.Storage != nil {
		c.Storage = cloneStorage(in.Storage)
	}

	if in.Sharding != nil {
		c.Sharding = cloneSharding(in.Sharding)
	}

	if in.HighAvailability != nil && in.HighAvailability.TargetMode != "" {
		c.HighAvailability = &driver.HighAvailability{TargetMode: in.HighAvailability.TargetMode}
	}
}

// connectionString derives the stable default connection string, matching the
// "mongodb+srv://<user>:<password>@<name>.mongocluster.cosmos.azure.com/..." form
// real Azure emits on the resource and from listConnectionStrings. Azure keeps the
// literal "<user>" and "<password>" placeholders: it never substitutes the real
// administrator login or the secret, so the string is derived from the (immutable)
// cluster name alone and is inherently stable across gets, patches and the action.
func connectionString(name string) string {
	return "mongodb+srv://<user>:<password>@" +
		strings.ToLower(name) + "." + hostNameSuffix + "/" + connStringOptions
}

// validateCluster rejects a cluster create/update with missing required fields.
func validateCluster(sub, rg, name, location string) error {
	switch {
	case sub == "":
		return cerrors.New(cerrors.InvalidArgument, "subscription is required")
	case rg == "":
		return cerrors.New(cerrors.InvalidArgument, "resource group is required")
	case name == "":
		return cerrors.New(cerrors.InvalidArgument, "cluster name is required")
	case location == "":
		return cerrors.New(cerrors.InvalidArgument, "location is required")
	default:
		return nil
	}
}

// The restore source messages are kept as constants so a long literal does not
// push the call sites past the line limit.
const (
	restoreSourceRequired    = "restoreParameters.sourceResourceId is required for a PointInTimeRestore"
	restoreSourceNotACluster = "restoreParameters.sourceResourceId %q is not a mongoCluster resource id"

	// clusterResourceIDSegments is the number of segments in a mongoCluster ARM id:
	// subscriptions/{sub}/resourceGroups/{rg}/providers/{ns}/{type}/{name}.
	clusterResourceIDSegments = 8
)

// restoreCreateMode is the createMode that copies an existing cluster.
const restoreCreateMode = "pointintimerestore"

// requireRestoreSource refuses a restore whose source cluster is missing, so a
// broken restore script fails the way Azure fails it instead of leaving an empty
// cluster that reports Ready (#2564).
func (m *Mock) requireRestoreSource(sub string, in *driver.ClusterInput) error {
	if in == nil || in.CreateMode == nil || !strings.EqualFold(*in.CreateMode, restoreCreateMode) {
		return nil
	}

	if in.RestoreParameters == nil || in.RestoreParameters.SourceResourceID == "" {
		return cerrors.New(cerrors.InvalidArgument, restoreSourceRequired)
	}

	sourceSub, sourceRG, sourceName := splitClusterResourceID(sub, in.RestoreParameters.SourceResourceID)
	if sourceName == "" {
		return cerrors.Newf(cerrors.InvalidArgument, restoreSourceNotACluster, in.RestoreParameters.SourceResourceID)
	}

	if _, ok := m.clusters.Get(clusterKey(sourceSub, sourceRG, sourceName)); !ok {
		return cerrors.Newf(cerrors.NotFound, "source cluster %q not found", in.RestoreParameters.SourceResourceID)
	}

	return nil
}

// splitClusterResourceID reads the subscription, resource group and name out of a
// mongoCluster ARM resource id. The id is read by position, so a resource group
// named "subscriptions" or a foreign namespace cannot pass for a mongoCluster,
// and the name comes back empty when the id is not one.
func splitClusterResourceID(fallbackSub, id string) (sub, rg, name string) {
	sub = fallbackSub
	parts := strings.Split(strings.Trim(id, "/"), "/")

	if len(parts) != clusterResourceIDSegments {
		return sub, "", ""
	}

	if !strings.EqualFold(parts[0], "subscriptions") ||
		!strings.EqualFold(parts[2], "resourceGroups") ||
		!strings.EqualFold(parts[4], "providers") ||
		!strings.EqualFold(parts[5], driver.ProviderNamespace) ||
		!strings.EqualFold(parts[6], driver.ClusterType) {
		return sub, "", ""
	}

	return parts[1], parts[3], parts[7]
}

// cloneStorage deep-copies a storage block so callers never alias the backing store.
func cloneStorage(in *driver.Storage) *driver.Storage {
	if in == nil {
		return nil
	}

	out := &driver.Storage{}

	if in.SizeGb != nil {
		v := *in.SizeGb
		out.SizeGb = &v
	}

	return out
}

// cloneSharding deep-copies a sharding block so callers never alias the backing store.
func cloneSharding(in *driver.Sharding) *driver.Sharding {
	if in == nil {
		return nil
	}

	out := &driver.Sharding{}

	if in.ShardCount != nil {
		v := *in.ShardCount
		out.ShardCount = &v
	}

	return out
}

// cloneCluster deep-copies a stored cluster so callers never alias the backing store.
func cloneCluster(c *driver.Cluster) driver.Cluster {
	out := *c
	out.Tags = maps.Clone(c.Tags)
	out.PreviewFeatures = slices.Clone(c.PreviewFeatures)
	out.Storage = cloneStorage(c.Storage)
	out.Sharding = cloneSharding(c.Sharding)

	if c.Compute != nil {
		comp := *c.Compute
		out.Compute = &comp
	}

	if c.HighAvailability != nil {
		ha := *c.HighAvailability
		out.HighAvailability = &ha
	}

	return out
}
