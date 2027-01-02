package resourcediscovery

import (
	"cmp"
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/features/intercept"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	loggingdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	monitoringdriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Drivers bundles the per-service drivers the engine reads from. Any field
// may be nil: the matching walker is skipped in that case. This keeps the
// engine usable in partial test wirings and during the staged rollout of
// per-service walkers in later phases.
type Drivers struct {
	Compute         computedriver.Compute
	Networking      netdriver.Networking
	Storage         storagedriver.Bucket
	Database        dbdriver.Database
	Serverless      serverlessdriver.Serverless
	Databricks      dbxdriver.Databricks
	Kubernetes      KubernetesClusters
	RelationalDB    RelationalDatabases
	ScaleSets       ScaleSets
	AppServicePlans AppServicePlans
	Secrets         secretsdriver.Secrets
	// KeyVaults surfaces Azure Key Vault vaults (Microsoft.KeyVault/vaults) in
	// the inventory, distinct from the managed secrets Secrets already walks.
	KeyVaults    secretsdriver.KeyVaultVaults
	ContainerReg crdriver.ContainerRegistry
	MessageQueue mqdriver.MessageQueue
	Notification notifdriver.Notification
	DNS          dnsdriver.DNS
	Logging      loggingdriver.Logging
	Cache        cachedriver.Cache
	LoadBalancer lbdriver.LoadBalancer
	Monitoring   monitoringdriver.Monitoring
	IAM          iamdriver.IAM

	// Taggers maps an AWS service token (segment 3 of an ARN, e.g. "kms",
	// "ecs", "elasticloadbalancing") to an adapter that tags/untags a resource
	// of that service by its full ARN. It extends the Resource Groups Tagging
	// API (TagResourceByARN/UntagResourceByARN) to services that are not reached
	// through the shared driver interfaces above, without widening every
	// services/*/driver. The provider owns each adapter (it knows the concrete
	// mock and how its tag store is keyed). A missing or nil entry degrades to
	// "tagging service … is not yet supported"; nothing here ever panics.
	Taggers map[string]ARNTagger

	// Extra holds provider-projected capabilities for services that don't fit
	// the shared driver interfaces (e.g. ML/GenAI). Each is walked generically.
	Extra []GenericResources
}

// ARNTagger tags and untags a resource addressed by its full ARN (or, for
// services whose Resource Groups Tagging identifier is not an arn:aws string,
// e.g. a Route 53 hosted-zone id, that identifier). Each provider wires one per
// taggable service that the shared driver interfaces do not already cover; the
// adapter bridges the RGT ARN to whatever key the service's own tag store uses
// (full ARN, bare name, or id) and calls the service's real tag method, so the
// tag lands in that service's own store and is visible through its own
// ListTagsForResource / Describe surface.
type ARNTagger interface {
	TagByARN(ctx context.Context, arn string, tags map[string]string) error
	UntagByARN(ctx context.Context, arn string, keys []string) error
}

// GenericResources lets a provider project arbitrary services/resources into
// the inventory when there is no shared services/*/driver interface to walk:
// the provider adapter does the projection and returns fully-formed rows.
type GenericResources interface {
	DiscoverResources(ctx context.Context) ([]DiscoveredResource, error)
}

// DiscoveredResource is a provider-neutral, fully-projected inventory row. The
// walker copies it onto an emitted Resource verbatim (filling Region from the
// engine default when empty), so the adapter owns service/type/id/arn/tags.
type DiscoveredResource struct {
	Service string
	Type    string
	ID      string
	ARN     string
	Region  string
	Tags    map[string]string
	Attrs   Attributes
}

// AppServicePlans is the discovery capability for App Service plans (Azure
// serverfarms): the resource that carries the SKU/tier an App Service or
// Function App is billed on. Provider-projected, like the other adapters.
type AppServicePlans interface {
	DiscoverAppServicePlans(ctx context.Context) ([]DiscoveredAppServicePlan, error)
}

// DiscoveredAppServicePlan is a provider-neutral projection of an App Service
// plan. Attrs.SKU/SKUTier carry the plan's pricing tier (F1/B1/P1v3/…), the
// primary cost signal for App Service / Functions.
type DiscoveredAppServicePlan struct {
	Name   string
	ARN    string
	Region string
	Tags   map[string]string
	Attrs  Attributes
}

// ScaleSets is the discovery capability for VM scale sets (Azure VMSS). Like the
// other adapter-projected capabilities, each cloud's mock lives in its provider
// package and wires a thin adapter that projects onto DiscoveredScaleSet.
type ScaleSets interface {
	DiscoverScaleSets(ctx context.Context) ([]DiscoveredScaleSet, error)
}

// DiscoveredScaleSet is a provider-neutral projection of a VM scale set. Attrs
// carries the SKU (name/tier/capacity) and the nested virtualMachineProfile
// properties (priority/licenseType/osType) a discoverer prices on.
type DiscoveredScaleSet struct {
	Name   string
	ARN    string
	Region string
	Tags   map[string]string
	Attrs  Attributes
}

// RelationalDatabases is the discovery capability for managed relational
// database servers/instances: RDS/Aurora, Azure SQL, Azure MySQL/PostgreSQL
// Flexible Server, Cloud SQL. Like KubernetesClusters, each cloud's relational
// mock lives in its provider package, so a thin adapter in the provider
// projects its databases onto DiscoveredDatabase rather than inverting the
// package layering.
type RelationalDatabases interface {
	DiscoverDatabases(ctx context.Context) ([]DiscoveredDatabase, error)
}

// DiscoveredDatabase is a provider-neutral projection of a managed relational
// database resource for the inventory walk. Type is the portable resource type
// (e.g. "DBInstance", "SqlServer", "MySqlFlexibleServer", "SqlInstance") that
// Resource Explorer / Resource Graph / Cloud Asset translate to the cloud's
// native type string. ARN is used verbatim as the identifier; Region falls back
// to the engine default when empty.
type DiscoveredDatabase struct {
	Name   string
	ARN    string
	Region string
	Type   string
	Tags   map[string]string

	// Service overrides the emitted Resource.Service. Empty means the default
	// relationaldb bucket; adapters set it for engines that a real cloud
	// exposes under a distinct service (e.g. AWS Redshift → "redshift").
	Service string

	// Attrs carries the same generic slots as Resource (SKU/Properties/…) so a
	// provider adapter can project a DB's compute SKU, storage, and HA mode
	// without a bespoke per-cloud struct.
	Attrs Attributes
}

// Attributes is the generic, resource-agnostic attribute set every Discovered*
// projection can carry, mirroring the slots on Resource. The walker copies it
// onto the emitted Resource verbatim, so no walker branches on resource type.
type Attributes struct {
	SKU         string
	SKUTier     string
	SKUCapacity int
	Kind        string
	ManagedBy   string
	Zones       []string
	Properties  map[string]any
}

// KubernetesClusters is the discovery capability for managed Kubernetes:
// EKS, GKE, and AKS. Each cloud's cluster mock lives in its provider package
// (there is no shared services/*/driver for it, unlike the portable services),
// so rather than import providers here (which would invert the package
// layering) each provider wires in a thin adapter that projects its clusters
// onto DiscoveredCluster.
type KubernetesClusters interface {
	DiscoverClusters(ctx context.Context) ([]DiscoveredCluster, error)
}

// DiscoveredCluster is a provider-neutral projection of a managed Kubernetes
// cluster for the inventory walk. NodeGroups holds the cluster's node-group /
// node-pool / agent-pool names, each surfaced as its own resource.
//
// Region and ResourceGroup feed the per-provider ARN/ID so the identifier
// matches the resource's real location rather than the engine default (GCP
// self-links embed the region; Azure IDs embed the resource group). Both may
// be empty; the walker then falls back to the engine's defaults.
//
// ARN, when set, is used verbatim as the cluster's identifier (e.g. the EKS
// mock's own ARN) instead of a rebuilt best-effort one; empty means build it.
type DiscoveredCluster struct {
	Name          string
	Region        string
	ResourceGroup string
	ARN           string
	Tags          map[string]string
	NodeGroups    []DiscoveredNodeGroup

	// Attrs carries the generic slots (SKU/Properties/…) for the cluster
	// resource, mirroring Resource.
	Attrs Attributes
}

// NodeGroupsFromNames builds name-only node groups (no per-pool attributes),
// for providers that don't yet project per-pool cost signals (EKS/GKE).
func NodeGroupsFromNames(names []string) []DiscoveredNodeGroup {
	out := make([]DiscoveredNodeGroup, 0, len(names))
	for _, n := range names {
		out = append(out, DiscoveredNodeGroup{Name: n})
	}

	return out
}

// DiscoveredNodeGroup is a cluster's node-group / node-pool / agent-pool
// projection. Name is surfaced as the NodeGroup resource's id; Attrs carries
// per-pool cost signals (SKU/vmSize, scaleSetPriority for Spot, count, …) that
// a provider adapter fills and the walker copies onto the emitted Resource.
type DiscoveredNodeGroup struct {
	Name  string
	Attrs Attributes
}

// Engine walks all configured service drivers and returns a normalized
// cross-service resource inventory.
type Engine struct {
	provider  string
	accountID string
	region    string
	drivers   Drivers

	// chain and native are set on the engine callers use (Intercepted).
	chain  *intercept.Chain
	native string
}

// New constructs an Engine. provider is one of "aws", "azure", "gcp".
// accountID is the AWS account ID, Azure subscription ID, or GCP project ID;
// it is embedded in the ARN/URN of each returned Resource. region is the
// default region used when a driver does not carry per-resource regions.
// drivers is passed by pointer because the struct is wider than the
// gocritic hugeParam threshold; passing nil for any field skips that walker.
func New(provider, accountID, region string, drivers *Drivers) *Engine {
	var d Drivers
	if drivers != nil {
		d = *drivers
	}

	return &Engine{
		provider:  provider,
		accountID: accountID,
		region:    region,
		drivers:   d,
	}
}

// AccountID returns the AWS account ID, Azure subscription ID, or GCP
// project ID the engine was constructed with. Exposed so handlers built on
// top of the engine (Resource Explorer, Resource Graph, Cloud Asset
// Inventory) don't have to ask their callers to supply the same value a
// second time when wiring up the server.
func (e *Engine) AccountID() string {
	return e.accountID
}

// Region returns the default region the engine was constructed with.
func (e *Engine) Region() string {
	return e.region
}

// list walks every configured driver and returns resources matching q.
// Filtering happens after collection: walkers always return their full set
// so tag/region resolution is consistent regardless of query shape. The result
// is in the order of the ARN, because drivers list in any order and callers page
// through it by position.
func (e *Engine) list(ctx context.Context, q *Query) ([]Resource, error) {
	// GCP drivers scope every list to one project; the inventory spans them all.
	ctx = scope.AllProjects(ctx)

	var out []Resource

	for _, walk := range e.walkers() {
		batch, err := walk(ctx)
		if err != nil {
			return nil, err
		}

		for i := range batch {
			if q.matches(&batch[i]) {
				out = append(out, batch[i])
			}
		}
	}

	slices.SortStableFunc(out, byARN)

	return out, nil
}

// byARN orders resources by ARN, then by type and ID for those that share one.
func byARN(a, b Resource) int { //nolint:gocritic // hugeParam: the signature slices.SortStableFunc needs
	return cmp.Or(
		cmp.Compare(a.ARN, b.ARN),
		cmp.Compare(a.Service, b.Service),
		cmp.Compare(a.Type, b.Type),
		cmp.Compare(a.ID, b.ID),
	)
}

// walkers returns the active walker functions, skipping any whose driver is nil.
func (e *Engine) walkers() []func(context.Context) ([]Resource, error) {
	var ws []func(context.Context) ([]Resource, error)

	if e.drivers.Compute != nil {
		ws = append(ws, e.walkCompute)
	}

	if e.drivers.Networking != nil {
		ws = append(ws, e.walkNetworking)
	}

	if e.drivers.Storage != nil {
		ws = append(ws, e.walkStorage)
	}

	if e.drivers.Database != nil {
		ws = append(ws, e.walkDatabase)
	}

	if e.drivers.Serverless != nil {
		ws = append(ws, e.walkServerless)
	}

	if e.drivers.Databricks != nil {
		ws = append(ws, e.walkDatabricks)
	}

	if e.drivers.Kubernetes != nil {
		ws = append(ws, e.walkKubernetes)
	}

	if e.drivers.RelationalDB != nil {
		ws = append(ws, e.walkRelationalDB)
	}

	if e.drivers.ScaleSets != nil {
		ws = append(ws, e.walkVMSS)
	}

	if e.drivers.Secrets != nil {
		ws = append(ws, e.walkSecrets)
	}

	if e.drivers.KeyVaults != nil {
		ws = append(ws, e.walkKeyVaults)
	}

	if e.drivers.ContainerReg != nil {
		ws = append(ws, e.walkContainerRegistry)
	}

	if e.drivers.MessageQueue != nil {
		ws = append(ws, e.walkMessageQueue)
	}

	if e.drivers.Notification != nil {
		ws = append(ws, e.walkNotification)
	}

	if e.drivers.DNS != nil {
		ws = append(ws, e.walkDNS)
	}

	if e.drivers.Logging != nil {
		ws = append(ws, e.walkLogging)
	}

	if e.drivers.Cache != nil {
		ws = append(ws, e.walkCache)
	}

	if e.drivers.LoadBalancer != nil {
		ws = append(ws, e.walkLoadBalancer)
	}

	if e.drivers.Monitoring != nil {
		ws = append(ws, e.walkMonitoring)
	}

	if e.drivers.IAM != nil {
		ws = append(ws, e.walkIAM)
	}

	if e.drivers.AppServicePlans != nil {
		ws = append(ws, e.walkAppServicePlans)
	}

	for i := range e.drivers.Extra {
		gr := e.drivers.Extra[i]
		if gr == nil {
			continue
		}

		walk := func(ctx context.Context) ([]Resource, error) {
			return e.walkGeneric(ctx, gr)
		}
		ws = append(ws, walk)
	}

	return ws
}
