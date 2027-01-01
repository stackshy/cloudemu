// Package search provides an in-memory mock of Azure AI Search
// (Microsoft.Search/searchServices), the ARM control plane (service lifecycle,
// admin/query keys, private links) and the search data plane (indexes,
// documents, indexers, data sources, skillsets, synonym maps, aliases).
package search

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	"github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	subsdriver "github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// Dimensions of the metrics this package emits.
const (
	dimService = "service"
	dimIndex   = "index"
	dimSKU     = "sku"
)

// Compile-time check that Mock implements the full surface.
var _ driver.AzureSearch = (*Mock)(nil)

const (
	searchProvider     = "Microsoft.Search"
	defaultSKU         = "standard"
	skuFree            = "free"
	skuBasic           = "basic"
	skuStandard2       = "standard2"
	skuStandard3       = "standard3"
	skuStorageL1       = "storage_optimized_l1"
	skuStorageL2       = "storage_optimized_l2"
	skuServerless      = "serverless"
	unitCount          = "Count"
	defaultHostingMode = "default"
	minServiceNameLen  = 2
	maxServiceNameLen  = 60
	maxReplicaCount    = 12
)

// Mock is the in-memory Azure AI Search service.
type Mock struct {
	containers.Reporter

	mu sync.Mutex

	services     *memstore.Store[*driver.Service]
	adminKeys    *memstore.Store[*driver.AdminKeys]
	queryKeys    *memstore.Store[*driver.QueryKey]
	sharedLinks  *memstore.Store[*driver.SharedPrivateLink]
	privateConns *memstore.Store[*driver.PrivateEndpointConnection]
	nspConfigs   *memstore.Store[*driver.NSPConfiguration]

	// Data-plane stores (keyed by service[/index]/name).
	indexes     *memstore.Store[*driver.Index]
	documents   *memstore.Store[map[string]any]
	indexers    *memstore.Store[*driver.Indexer]
	indexerRuns *memstore.Store[*driver.IndexerStatus]
	dataSources *memstore.Store[*driver.DataSource]
	skillsets   *memstore.Store[*driver.Skillset]
	synonymMaps *memstore.Store[*driver.SynonymMap]
	aliases     *memstore.Store[*driver.Alias]

	seq        atomic.Int64
	opts       *config.Options
	monitoring mondriver.Monitoring
}

// New creates a new Azure AI Search mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		services:     memstore.New[*driver.Service](),
		adminKeys:    memstore.New[*driver.AdminKeys](),
		queryKeys:    memstore.New[*driver.QueryKey](),
		sharedLinks:  memstore.New[*driver.SharedPrivateLink](),
		privateConns: memstore.New[*driver.PrivateEndpointConnection](),
		nspConfigs:   memstore.New[*driver.NSPConfiguration](),
		indexes:      memstore.New[*driver.Index](),
		documents:    memstore.New[map[string]any](),
		indexers:     memstore.New[*driver.Indexer](),
		indexerRuns:  memstore.New[*driver.IndexerStatus](),
		dataSources:  memstore.New[*driver.DataSource](),
		skillsets:    memstore.New[*driver.Skillset](),
		synonymMaps:  memstore.New[*driver.SynonymMap](),
		aliases:      memstore.New[*driver.Alias](),
		opts:         opts,
	}
}

// SetMonitoring wires a monitoring backend for auto-metric emission.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) { m.monitoring = mon }

// --- shared helpers ---

func (m *Mock) now() string { return m.opts.Clock.Now().UTC().Format(time.RFC3339) }

func key(parts ...string) string { return strings.Join(parts, "/") }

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

func (m *Mock) etag() string {
	return fmt.Sprintf(`"%016x"`, m.seq.Add(1))
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: searchProvider, MetricName: metricName, Value: value,
		Unit: unitCount, Dimensions: dims, Timestamp: m.opts.Clock.Now(),
	}})
}

func skuOrDefault(s string) string {
	if s == "" {
		return defaultSKU
	}

	return s
}

func hashHex(parts ...string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(parts, ":")))
	h2 := fnv.New64a()
	_, _ = h2.Write([]byte(strings.Join(parts, ":") + "#k"))

	return fmt.Sprintf("%016x%016x", h.Sum64(), h2.Sum64())
}

// --- Services ---

func cloneService(s *driver.Service) *driver.Service {
	out := *s
	out.Tags = copyMap(s.Tags)
	out.Identity = s.Identity.Clone()

	return &out
}

func validateServiceConfig(cfg *driver.ServiceConfig) error {
	switch {
	case cfg.Name == "":
		return errors.New(errors.InvalidArgument, "service name is required")
	case cfg.ResourceGroup == "":
		return errors.New(errors.InvalidArgument, "resource group is required")
	case cfg.Location == "":
		return errors.New(errors.InvalidArgument, "location is required")
	}

	if err := validateServiceName(cfg.Name); err != nil {
		return err
	}

	if err := validateSKU(cfg.SKUName); err != nil {
		return err
	}

	if err := validateHostingMode(cfg.HostingMode); err != nil {
		return err
	}

	return validateReplicasAndPartitions(cfg.ReplicaCount, cfg.PartitionCount)
}

func validateServiceName(name string) error {
	if len(name) < minServiceNameLen || len(name) > maxServiceNameLen {
		return errors.Newf(errors.InvalidArgument, "search service name %q must be between 2 and 60 characters", name)
	}

	if strings.Contains(name, "--") {
		return errors.Newf(errors.InvalidArgument, "search service name %q must not contain consecutive hyphens", name)
	}

	if !isLowerAlnum(name[0]) || !isLowerAlnum(name[1]) {
		return errors.Newf(errors.InvalidArgument, "search service name %q must start with two lowercase letters or digits", name)
	}

	last := name[len(name)-1]
	if !isLowerAlnum(last) {
		return errors.Newf(errors.InvalidArgument, "search service name %q must end with a lowercase letter or digit", name)
	}

	for i := range len(name) {
		c := name[i]
		if !isLowerAlnum(c) && c != '-' {
			return errors.Newf(errors.InvalidArgument, "search service name %q may contain only lowercase letters, digits and hyphens", name)
		}
	}

	return nil
}

func isLowerAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func validateSKU(sku string) error {
	if sku == "" {
		return nil
	}

	switch strings.ToLower(sku) {
	case skuFree, skuBasic, defaultSKU, skuStandard2, skuStandard3, skuStorageL1, skuStorageL2, skuServerless:
		return nil
	default:
		return errors.Newf(errors.InvalidArgument, "invalid search service sku %q", sku)
	}
}

func validateHostingMode(mode string) error {
	if mode == "" {
		return nil
	}

	switch strings.ToLower(mode) {
	case defaultHostingMode, "highdensity":
		return nil
	default:
		return errors.Newf(errors.InvalidArgument, "invalid hostingMode %q: must be default or highDensity", mode)
	}
}

func validateReplicasAndPartitions(replicas, partitions int) error {
	if replicas < 0 || replicas > maxReplicaCount {
		return errors.Newf(errors.InvalidArgument, "replicaCount %d must be between 1 and 12", replicas)
	}

	//nolint:mnd // Azure AI Search documented valid partition counts (1, 2, 3, 4, 6, 12).
	switch partitions {
	case 0, 1, 2, 3, 4, 6, 12:
		return nil
	default:
		return errors.Newf(errors.InvalidArgument, "partitionCount %d must be one of 1, 2, 3, 4, 6, or 12", partitions)
	}
}

// checkGlobalNameUnique refuses a name that a service of another resource group
// or subscription has: it is the host name of the service.
func (m *Mock) checkGlobalNameUnique(ctx context.Context, resourceGroup, name string) error {
	for _, existingSvc := range m.services.All() {
		if strings.EqualFold(existingSvc.Name, name) &&
			(!strings.EqualFold(existingSvc.ResourceGroup, resourceGroup) || !scope.Lists(ctx, existingSvc.Subscription)) {
			return errors.Newf(errors.AlreadyExists, "search service name %q is already in use", name)
		}
	}

	return nil
}

// service returns the service of (resourceGroup, name) in the subscription of
// the call.
func (m *Mock) service(ctx context.Context, resourceGroup, name string) (*driver.Service, bool) {
	s, ok := m.services.Get(key(resourceGroup, name))
	if !ok || !scope.Lists(ctx, s.Subscription) {
		return nil, false
	}

	return s, true
}

// serviceSub returns the subscription of a service, or "" when the call reaches
// none.
func (m *Mock) serviceSub(ctx context.Context, resourceGroup, name string) string {
	s, ok := m.service(ctx, resourceGroup, name)
	if !ok {
		return ""
	}

	return s.Subscription
}

func updateExistingService(existing *driver.Service, cfg *driver.ServiceConfig, replicas, partitions int) (*driver.Service, error) {
	if subsdriver.NormalizeLocation(existing.Location) != subsdriver.NormalizeLocation(cfg.Location) {
		return nil, errors.Newf(
			errors.FailedPrecondition,
			"cannot change location of existing search service %q from %q to %q",
			cfg.Name, existing.Location, cfg.Location,
		)
	}

	updated := *existing
	updated.SKUName = skuOrDefault(cfg.SKUName)
	updated.ReplicaCount = replicas
	updated.PartitionCount = partitions
	updated.Tags = copyMap(cfg.Tags)

	if cfg.Identity != nil {
		updated.Identity = azureidentity.Resolve(cfg.Identity, updated.ID)
	}

	if cfg.DisableLocalAuth != nil {
		updated.DisableLocalAuth = *cfg.DisableLocalAuth
	}

	return &updated, nil
}

//nolint:gocritic // cfg matches the driver signature; copied once on entry.
func (m *Mock) CreateService(ctx context.Context, cfg driver.ServiceConfig) (*driver.Service, error) {
	if err := validateServiceConfig(&cfg); err != nil {
		return nil, err
	}

	svc, created, err := m.upsertService(ctx, &cfg)
	if err != nil {
		return nil, err
	}

	if created {
		m.emitMetric(ctx, "service/count", 1, map[string]string{dimSKU: svc.SKUName})
	}

	return svc, nil
}

func (m *Mock) upsertService(ctx context.Context, cfg *driver.ServiceConfig) (*driver.Service, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkGlobalNameUnique(ctx, cfg.ResourceGroup, cfg.Name); err != nil {
		return nil, false, err
	}

	k := key(cfg.ResourceGroup, cfg.Name)
	replicas := max(cfg.ReplicaCount, 1)
	partitions := max(cfg.PartitionCount, 1)

	if existing, ok := m.services.Get(k); ok {
		updated, err := updateExistingService(existing, cfg, replicas, partitions)
		if err != nil {
			return nil, false, err
		}

		m.services.Set(k, updated)

		return cloneService(updated), false, nil
	}

	hosting := cfg.HostingMode
	if hosting == "" {
		hosting = defaultHostingMode
	}

	sub := scope.SubscriptionOr(ctx, m.opts.AccountID)
	id := idgen.AzureID(sub, cfg.ResourceGroup, searchProvider, "searchServices", cfg.Name)
	svc := &driver.Service{
		ID:                id,
		Name:              cfg.Name,
		ResourceGroup:     cfg.ResourceGroup,
		Subscription:      sub,
		Location:          cfg.Location,
		SKUName:           skuOrDefault(cfg.SKUName),
		ReplicaCount:      replicas,
		PartitionCount:    partitions,
		HostingMode:       hosting,
		DisableLocalAuth:  cfg.DisableLocalAuth != nil && *cfg.DisableLocalAuth,
		Identity:          azureidentity.Resolve(cfg.Identity, id),
		Endpoint:          "https://" + cfg.Name + ".search.windows.net",
		Status:            driver.StatusRunning,
		ProvisioningState: driver.StateSucceeded,
		UpgradeAvailable:  upgradeNotAvailable,
		Tags:              copyMap(cfg.Tags),
		CreatedAt:         m.now(),
	}
	m.services.Set(k, svc)

	return cloneService(svc), true, nil
}

func (m *Mock) GetService(ctx context.Context, resourceGroup, name string) (*driver.Service, error) {
	s, ok := m.service(ctx, resourceGroup, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "search service %q not found", name)
	}

	return cloneService(s), nil
}

// DeleteService removes a search service with its admin and query keys, shared
// private links, private endpoint connections and every data-plane object
// (indexes, documents, indexers, data sources, skillsets, synonym maps and
// aliases), so a same-name recreate starts empty.
func (m *Mock) DeleteService(ctx context.Context, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, m.serviceSub(ctx, resourceGroup, name), resourceGroup, "Microsoft.Search/searchServices", name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.service(ctx, resourceGroup, name); !ok {
		return errors.Newf(errors.NotFound, "search service %q not found", name)
	}

	m.dropService(resourceGroup, name)

	return nil
}

// Purge deletes every search service in the resource group, with
// everything under it. It backs the ARM resource-group delete cascade.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, s := range m.services.All() {
		if (scope.Scope{Subscription: s.Subscription, ResourceGroup: s.ResourceGroup}).InResourceGroup(in.Subscription, in.ResourceGroup) {
			m.dropService(s.ResourceGroup, s.Name)
		}
	}

	return nil
}

// dropService removes a service record and every control-plane child (keyed
// "{rg}/{name}/...") and data-plane object (keyed "{name}/...") under it.
func (m *Mock) dropService(resourceGroup, name string) {
	m.services.Delete(key(resourceGroup, name))
	m.adminKeys.Delete(key(resourceGroup, name))

	control := key(resourceGroup, name) + "/"
	deleteUnder(m.queryKeys, control)
	deleteUnder(m.sharedLinks, control)
	deleteUnder(m.privateConns, control)
	deleteUnder(m.nspConfigs, control)

	data := name + "/"
	deleteUnder(m.indexes, data)
	deleteUnder(m.documents, data)
	deleteUnder(m.indexers, data)
	deleteUnder(m.indexerRuns, data)
	deleteUnder(m.dataSources, data)
	deleteUnder(m.skillsets, data)
	deleteUnder(m.synonymMaps, data)
	deleteUnder(m.aliases, data)
}

// deleteUnder removes every entry of store whose key starts with prefix. Each
// prefix ends in "/", so a service named "a" never reaches "ab"'s entries.
func deleteUnder[V any](store *memstore.Store[V], prefix string) {
	for _, k := range store.Keys() {
		if strings.HasPrefix(k, prefix) {
			store.Delete(k)
		}
	}
}

// UpdateService updates replica count, partition count, and tags on a search
// service. Callers that need to update disableLocalAuth or identity use
// PatchService.
func (m *Mock) UpdateService(
	ctx context.Context, resourceGroup, name string, replicas, partitions int, tags map[string]string,
) (*driver.Service, error) {
	return m.PatchService(ctx, resourceGroup, name, driver.ServiceUpdate{
		ReplicaCount:   replicas,
		PartitionCount: partitions,
		Tags:           tags,
	})
}

// PatchService applies partial updates to a search service, preserving omitted
// fields such as disableLocalAuth and identity.
//
//cloudemu:name UpdateService
func (m *Mock) PatchService(
	ctx context.Context, resourceGroup, name string, upd driver.ServiceUpdate,
) (*driver.Service, error) {
	if err := validateReplicasAndPartitions(upd.ReplicaCount, upd.PartitionCount); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	k := key(resourceGroup, name)

	s, ok := m.service(ctx, resourceGroup, name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "search service %q not found", name)
	}

	updated := *s
	if upd.ReplicaCount > 0 {
		updated.ReplicaCount = upd.ReplicaCount
	}

	if upd.PartitionCount > 0 {
		updated.PartitionCount = upd.PartitionCount
	}

	if upd.DisableLocalAuth != nil {
		updated.DisableLocalAuth = *upd.DisableLocalAuth
	}

	if upd.Identity != nil {
		updated.Identity = azureidentity.Resolve(upd.Identity, updated.ID)
	}

	if upd.Tags != nil {
		updated.Tags = copyMap(upd.Tags)
	}

	m.services.Set(k, &updated)

	return cloneService(&updated), nil
}

func (m *Mock) ListServicesByResourceGroup(ctx context.Context, resourceGroup string) ([]driver.Service, error) {
	out := make([]driver.Service, 0)

	for _, s := range m.services.All() {
		if strings.EqualFold(s.ResourceGroup, resourceGroup) && scope.Lists(ctx, s.Subscription) {
			out = append(out, *cloneService(s))
		}
	}

	return out, nil
}

func (m *Mock) ListServices(ctx context.Context) ([]driver.Service, error) {
	all := m.services.All()
	out := make([]driver.Service, 0, len(all))

	for _, s := range all {
		if !scope.Lists(ctx, s.Subscription) {
			continue
		}

		out = append(out, *cloneService(s))
	}

	return out, nil
}

func (m *Mock) requireService(ctx context.Context, resourceGroup, name string) error {
	if _, ok := m.service(ctx, resourceGroup, name); !ok {
		return errors.Newf(errors.NotFound, "search service %q not found", name)
	}

	return nil
}
