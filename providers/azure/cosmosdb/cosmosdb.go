// Package cosmosdb provides an in-memory mock implementation of Azure Cosmos DB.
package cosmosdb

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Scan/query filter operator constants.
const (
	OpEqual        = "="
	OpNotEqual     = "!="
	OpLessThan     = "<"
	OpGreaterThan  = ">"
	OpLessEqual    = "<="
	OpGreaterEqual = ">="
	OpContains     = "CONTAINS"
	OpBeginsWith   = "BEGINS_WITH"
	OpBetween      = "BETWEEN"
)

// Change feed and TTL constants.
const (
	ViewNewImage     = "NEW_IMAGE"
	ViewOldImage     = "OLD_IMAGE"
	ViewNewAndOld    = "NEW_AND_OLD_IMAGES"
	ViewKeysOnly     = "KEYS_ONLY"
	maxFeedRecords   = 1000
	defaultFeedLimit = 100
)

// Compile-time check that Mock implements driver.Database.
var _ driver.Database = (*Mock)(nil)

type tableData struct {
	config        driver.TableConfig
	items         *memstore.Store[map[string]any]
	ttlConfig     driver.TTLConfig
	streamConfig  driver.StreamConfig
	streamRecords []driver.StreamRecord
	seqCounter    atomic.Int64
	tags          map[string]string
}

// Mock is an in-memory mock implementation of Azure Cosmos DB.
type Mock struct {
	mu     sync.RWMutex
	tables map[string]*tableData
	// accountAttrs holds Cosmos-account cost attributes per table, for the
	// TableAttributes discovery capability.
	accountAttrs map[string]driver.AccountAttributes
	opts         *config.Options
	monitoring   mondriver.Monitoring
	// functionSink delivers a just-created-or-updated document to any Azure
	// Function whose function.json declares a matching cosmosDBTrigger
	// binding, mirroring Cosmos's change feed. Wired via
	// SetFunctionTriggerSink; nil (the default) disables delivery.
	functionSink CosmosFunctionTriggerSink
	// meta holds the Cosmos resource state beside the item tables (databases,
	// offers, container settings, RBAC, scripts).
	meta *Meta
}

// Meta returns the Cosmos resource state store the wire layer reads and
// writes.
func (m *Mock) Meta() *Meta {
	return m.meta
}

// Compile-time check that Mock satisfies the optional TableAttributes
// discovery capability, so a signature typo fails the build rather than
// silently failing the runtime type assertion in walkDatabase.
var _ driver.TableAttributes = (*Mock)(nil)

// SetTableAttributes seeds the Cosmos-account cost attributes for a table.
//
//nolint:gocritic // hugeParam: attrs mirrors the optional-capability signature.
func (m *Mock) SetTableAttributes(table string, attrs driver.AccountAttributes) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.accountAttrs == nil {
		m.accountAttrs = make(map[string]driver.AccountAttributes)
	}

	m.accountAttrs[table] = attrs
}

// UpdateTableAttributes atomically applies fn to a table's stored Cosmos-account
// attributes (Azure databaseAccounts PATCH, DatabaseAccountsClient.Update),
// seeding the common defaults (GlobalDocumentDB/Standard offer) first if none
// were set yet. Routed through the same mutex as Set/Get rather than a
// Get-then-Set pair, so a concurrent PATCH/create can never lose an update.
func (m *Mock) UpdateTableAttributes(
	_ context.Context, table string, fn func(driver.AccountAttributes) driver.AccountAttributes,
) (driver.AccountAttributes, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.accountAttrs == nil {
		m.accountAttrs = make(map[string]driver.AccountAttributes)
	}

	cur, ok := m.accountAttrs[table]
	if !ok {
		cur = driver.AccountAttributes{Kind: "GlobalDocumentDB", OfferType: "Standard"}
	}

	updated := fn(cur)
	m.accountAttrs[table] = updated

	return updated, nil
}

// AccountTables returns the names of tables that have been registered as Cosmos
// DB accounts (i.e. had account attributes seeded through SetTableAttributes),
// sorted for a deterministic listing. Data-plane containers, which never carry
// account attributes, are excluded, so an ARM account list returns only real
// accounts, not the SQL containers sharing this driver.
func (m *Mock) AccountTables() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	names := make([]string, 0, len(m.accountAttrs))
	for name := range m.accountAttrs {
		names = append(names, name)
	}

	sort.Strings(names)

	return names
}

// TableAttributes implements the database TableAttributes optional capability,
// returning the seeded attributes or the common defaults (GlobalDocumentDB /
// Standard offer) so a cost discoverer always sees a valid account shape.
func (m *Mock) TableAttributes(_ context.Context, table string) (driver.AccountAttributes, error) {
	m.mu.RLock()
	a, ok := m.accountAttrs[table]
	m.mu.RUnlock()

	if !ok {
		return driver.AccountAttributes{Kind: "GlobalDocumentDB", OfferType: "Standard"}, nil
	}

	if a.Kind == "" {
		a.Kind = "GlobalDocumentDB"
	}

	if a.OfferType == "" {
		a.OfferType = "Standard"
	}

	return a, nil
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// Clock exposes the mock's injected clock so the Cosmos wire handler can drive
// its container-TTL expiry and write-time timestamps from the same clock,
// letting a FakeClock set on the provider make those deterministic in tests.
func (m *Mock) Clock() config.Clock {
	return m.opts.Clock
}

func (m *Mock) emitMetric(container string, metrics map[string]float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	data := make([]mondriver.MetricDatum, 0, len(metrics))

	for name, value := range metrics {
		data = append(data, mondriver.MetricDatum{
			Namespace:  "Microsoft.DocumentDB/databaseAccounts",
			MetricName: name,
			Value:      value,
			Unit:       "Count", // every metric here is a Count in Azure Monitor
			Dimensions: map[string]string{"containerName": container},
			Timestamp:  now,
		})
	}

	_ = m.monitoring.PutMetricData(context.Background(), data)
}

// New creates a new Cosmos DB mock.
func New(opts *config.Options) *Mock {
	return &Mock{tables: make(map[string]*tableData), opts: opts, meta: NewMeta(opts.Clock)}
}

func itemKey(cfg driver.TableConfig, item map[string]any) string {
	pk := fmt.Sprintf("%v", item[cfg.PartitionKey])
	if cfg.SortKey != "" {
		return pk + ":" + fmt.Sprintf("%v", item[cfg.SortKey])
	}

	return pk
}

// CreateTable creates a new container (table) in Cosmos DB.
func (m *Mock) CreateTable(_ context.Context, cfg driver.TableConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.tables[cfg.Name]; exists {
		return cerrors.Newf(cerrors.AlreadyExists, "container %s already exists", cfg.Name)
	}

	m.tables[cfg.Name] = &tableData{config: cfg, items: memstore.New[map[string]any]()}
	m.meta.touchContainer(cfg.Name)

	return nil
}

// DeleteTable deletes a container (table) from Cosmos DB.
func (m *Mock) DeleteTable(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.tables[name]; !exists {
		return cerrors.Newf(cerrors.NotFound, "container %s not found", name)
	}

	delete(m.tables, name)
	m.meta.forgetContainerTime(name)

	return nil
}

// PurgeAccount fully tears down a Cosmos databaseAccount's driver footprint: the
// account's own table, every data-plane container table in its namespace (the
// tables whose name is prefixed "{account}/"), and the account's discovery
// attributes (accountAttrs). A plain DeleteTable removes only the single named
// table, which left the deleted account visible in AccountTables and its
// container tables live; PurgeAccount is the account-delete teardown that makes
// a deleted account stop listing and a same-name recreate start from an empty
// namespace.
func (m *Mock) PurgeAccount(account string) {
	// Guard against an empty account: prefix "" makes HasPrefix always true, so an
	// empty account would match and delete every table (a match-all data-loss
	// footgun). Purging the empty/default account is a no-op.
	if account == "" {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.tables, account)
	delete(m.accountAttrs, account)
	m.meta.forgetContainerTime(account)

	prefix := account + "/"
	for name := range m.tables {
		if strings.HasPrefix(name, prefix) {
			delete(m.tables, name)
			m.meta.forgetContainerTime(name)
		}
	}
}

// DescribeTable returns the configuration of a container (table).
func (m *Mock) DescribeTable(_ context.Context, name string) (*driver.TableConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[name]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", name)
	}

	cfg := td.config

	return &cfg, nil
}

// ListTables lists all containers (tables) in Cosmos DB.
func (m *Mock) ListTables(_ context.Context) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	names := make([]string, 0, len(m.tables))

	for name := range m.tables {
		names = append(names, name)
	}

	return names, nil
}

// PutItem stores an item in a container.
func (m *Mock) PutItem(ctx context.Context, table string, item map[string]any) error {
	m.mu.Lock()

	td, exists := m.tables[table]
	if !exists {
		m.mu.Unlock()
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	key := itemKey(td.config, item)
	oldItem, hadOld := td.items.Get(key)
	item = maps.Clone(item)
	td.items.Set(key, item)
	m.recordStreamEvent(td, oldItem, item, hadOld)
	trigger := maps.Clone(item)
	m.mu.Unlock()

	m.emitMetric(table, map[string]float64{"TotalRequests": 1, "TotalRequestUnits": 1})
	m.dispatchFunctionTrigger(ctx, table, trigger)

	return nil
}

// GetItem retrieves an item from a container by key.
func (m *Mock) GetItem(_ context.Context, table string, key map[string]any) (map[string]any, error) {
	m.mu.RLock()
	td, exists := m.tables[table]
	m.mu.RUnlock()

	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	k := itemKey(td.config, key)
	item, ok := td.items.Get(k)

	if !ok {
		return nil, cerrors.New(cerrors.NotFound, "item not found")
	}

	if m.isItemExpired(td, item) {
		td.items.Delete(k)
		return nil, cerrors.New(cerrors.NotFound, "item not found")
	}

	m.emitMetric(table, map[string]float64{"TotalRequests": 1, "TotalRequestUnits": 1})

	return maps.Clone(item), nil
}

// UpdateItem applies partial updates to an existing document in a container.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateItem(ctx context.Context, input driver.UpdateItemInput) (map[string]any, error) {
	m.mu.Lock()

	td, exists := m.tables[input.Table]
	if !exists {
		m.mu.Unlock()
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", input.Table)
	}

	k := itemKey(td.config, input.Key)
	item, ok := td.items.Get(k)

	if !ok {
		m.mu.Unlock()
		return nil, cerrors.New(cerrors.NotFound, "item not found")
	}

	oldItem := copyItem(item)

	updated, err := driver.ApplyUpdate(copyItem(item), input)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}

	td.items.Set(k, updated)
	m.recordStreamEvent(td, oldItem, updated, true)
	trigger := maps.Clone(updated)
	m.mu.Unlock()

	m.emitMetric(input.Table, map[string]float64{"TotalRequests": 1, "TotalRequestUnits": 1})
	m.dispatchFunctionTrigger(ctx, input.Table, trigger)

	return maps.Clone(updated), nil
}

// DeleteItem deletes an item from a container by key.
func (m *Mock) DeleteItem(_ context.Context, table string, key map[string]any) error {
	m.mu.Lock()

	td, exists := m.tables[table]
	if !exists {
		m.mu.Unlock()
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	k := itemKey(td.config, key)
	oldItem, hadOld := td.items.Get(k)
	td.items.Delete(k)

	if hadOld {
		m.recordStreamRemove(td, oldItem)
	}

	m.mu.Unlock()

	m.emitMetric(table, map[string]float64{"TotalRequests": 1, "TotalRequestUnits": 1})

	return nil
}

// Query executes a query against a container.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Query(_ context.Context, input driver.QueryInput) (*driver.QueryResult, error) {
	m.mu.RLock()
	td, exists := m.tables[input.Table]
	m.mu.RUnlock()

	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", input.Table)
	}

	pkField, skField, err := resolveKeyFields(td, input.IndexName)
	if err != nil {
		return nil, err
	}

	matched := m.matchQueryItems(td, pkField, skField, &input)

	limit := input.Limit
	if limit <= 0 {
		limit = 100
	}

	// Order by the queried keys (index keys for GSI queries); the
	// continuation key carries base + index keys like the real service.
	keyFields := []string{td.config.PartitionKey, td.config.SortKey}
	if input.IndexName != "" {
		keyFields = append(keyFields, pkField, skField)
	}
	result, err := driver.PageOrdered(matched, pkField, skField, keyFields,
		limit, input.PageToken, input.ExclusiveStartKey, input.SortDescending,
		func(it map[string]any) string { return itemKey(td.config, it) })
	if err != nil {
		return nil, err
	}

	m.emitMetric(input.Table, map[string]float64{"TotalRequests": 1, "TotalRequestUnits": float64(len(result.Items))})

	return result, nil
}

func resolveKeyFields(td *tableData, indexName string) (pkField, skField string, err error) {
	pkField = td.config.PartitionKey
	skField = td.config.SortKey

	if indexName == "" {
		return pkField, skField, nil
	}

	for _, gsi := range td.config.GSIs {
		if gsi.Name == indexName {
			return gsi.PartitionKey, gsi.SortKey, nil
		}
	}

	return "", "", cerrors.Newf(cerrors.NotFound, "index %s not found", indexName)
}

// Scan scans all items in a container with optional filters.
func (m *Mock) Scan(_ context.Context, input driver.ScanInput) (*driver.QueryResult, error) {
	m.mu.RLock()
	td, exists := m.tables[input.Table]
	m.mu.RUnlock()

	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", input.Table)
	}

	allItems := td.items.All()

	var matched []map[string]any

	for _, item := range allItems {
		if m.isItemExpired(td, item) {
			continue
		}

		if matchesFilters(item, input.Filters) {
			matched = append(matched, item)
		}
	}

	limit := input.Limit
	if limit <= 0 {
		limit = 100
	}

	result, err := driver.PageOrdered(matched,
		td.config.PartitionKey, td.config.SortKey,
		[]string{td.config.PartitionKey, td.config.SortKey},
		limit, input.PageToken, input.ExclusiveStartKey, false,
		func(it map[string]any) string { return itemKey(td.config, it) })
	if err != nil {
		return nil, err
	}

	m.emitMetric(input.Table, map[string]float64{"TotalRequests": 1, "TotalRequestUnits": float64(len(result.Items))})

	return result, nil
}

// BatchPutItems stores multiple items in a container.
func (m *Mock) BatchPutItems(ctx context.Context, table string, items []map[string]any) error {
	m.mu.Lock()

	td, exists := m.tables[table]
	if !exists {
		m.mu.Unlock()
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	triggers := make([]map[string]any, 0, len(items))

	for _, item := range items {
		key := itemKey(td.config, item)
		oldItem, hadOld := td.items.Get(key)
		item = maps.Clone(item)
		td.items.Set(key, item)
		m.recordStreamEvent(td, oldItem, item, hadOld)
		triggers = append(triggers, maps.Clone(item))
	}

	m.mu.Unlock()

	for _, trigger := range triggers {
		m.dispatchFunctionTrigger(ctx, table, trigger)
	}

	return nil
}

// BatchGetItems retrieves multiple items from a container by keys.
func (m *Mock) BatchGetItems(_ context.Context, table string, keys []map[string]any) ([]map[string]any, error) {
	m.mu.RLock()
	td, exists := m.tables[table]
	m.mu.RUnlock()

	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	var results []map[string]any

	for _, key := range keys {
		if item, ok := td.items.Get(itemKey(td.config, key)); ok {
			results = append(results, maps.Clone(item))
		}
	}

	return results, nil
}

func compareValues(a, b string) int {
	fa, errA := strconv.ParseFloat(a, 64)
	fb, errB := strconv.ParseFloat(b, 64)

	if errA == nil && errB == nil {
		if fa < fb {
			return -1
		}

		if fa > fb {
			return 1
		}

		return 0
	}

	if a < b {
		return -1
	}

	if a > b {
		return 1
	}

	return 0
}

func applySortCondition(itemVal, op, condVal string, condValEnd any) bool {
	switch op {
	case OpEqual:
		return itemVal == condVal
	case OpLessThan:
		return compareValues(itemVal, condVal) < 0
	case OpGreaterThan:
		return compareValues(itemVal, condVal) > 0
	case OpLessEqual:
		return compareValues(itemVal, condVal) <= 0
	case OpGreaterEqual:
		return compareValues(itemVal, condVal) >= 0
	case OpBeginsWith:
		return strings.HasPrefix(itemVal, condVal)
	case OpBetween:
		endVal := fmt.Sprintf("%v", condValEnd)
		return compareValues(itemVal, condVal) >= 0 && compareValues(itemVal, endVal) <= 0
	default:
		return false
	}
}

func matchesFilters(item map[string]any, filters []driver.ScanFilter) bool {
	for _, f := range filters {
		if !matchesSingleScanFilter(item, f) {
			return false
		}
	}

	return true
}

func matchesSingleScanFilter(item map[string]any, f driver.ScanFilter) bool {
	val := fmt.Sprintf("%v", item[f.Field])
	condVal := fmt.Sprintf("%v", f.Value)

	switch f.Op {
	case OpEqual:
		return val == condVal
	case OpNotEqual:
		return val != condVal
	case OpLessThan:
		return compareValues(val, condVal) < 0
	case OpGreaterThan:
		return compareValues(val, condVal) > 0
	case OpLessEqual:
		return compareValues(val, condVal) <= 0
	case OpGreaterEqual:
		return compareValues(val, condVal) >= 0
	case OpContains:
		return strings.Contains(val, condVal)
	case OpBeginsWith:
		return strings.HasPrefix(val, condVal)
	default:
		return false
	}
}

func (m *Mock) matchQueryItems(
	td *tableData, pkField, skField string, input *driver.QueryInput,
) []map[string]any {
	allItems := td.items.All()

	var matched []map[string]any

	for _, item := range allItems {
		if m.isItemExpired(td, item) {
			continue
		}

		pkVal := fmt.Sprintf("%v", item[pkField])
		if pkVal != fmt.Sprintf("%v", input.KeyCondition.PartitionVal) {
			continue
		}

		if input.KeyCondition.SortOp != "" && skField != "" {
			skVal := fmt.Sprintf("%v", item[skField])
			condSK := fmt.Sprintf("%v", input.KeyCondition.SortVal)

			if !applySortCondition(skVal, input.KeyCondition.SortOp, condSK, input.KeyCondition.SortValEnd) {
				continue
			}
		}

		matched = append(matched, item)
	}

	return matched
}

// UpdateTTL configures TTL for a container.
func (m *Mock) UpdateTTL(_ context.Context, table string, cfg driver.TTLConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	td, exists := m.tables[table]
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	td.ttlConfig = cfg

	return nil
}

// DescribeTTL returns the TTL configuration for a container.
func (m *Mock) DescribeTTL(_ context.Context, table string) (*driver.TTLConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[table]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	cfg := td.ttlConfig

	return &cfg, nil
}

// UpdateStreamConfig configures the change feed for a container.
func (m *Mock) UpdateStreamConfig(_ context.Context, table string, cfg driver.StreamConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	td, exists := m.tables[table]
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	td.streamConfig = cfg

	return nil
}

// GetStreamRecords returns change feed records after the given token.
func (m *Mock) GetStreamRecords(
	_ context.Context, table string, limit int, token string,
) (*driver.StreamIterator, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[table]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	if !td.streamConfig.Enabled {
		return nil, cerrors.New(cerrors.FailedPrecondition, "change feed not enabled")
	}

	return filterFeedRecords(td.streamRecords, limit, token), nil
}

func filterFeedRecords(records []driver.StreamRecord, limit int, token string) *driver.StreamIterator {
	if limit <= 0 {
		limit = defaultFeedLimit
	}

	startIdx := 0

	if token != "" {
		for i, r := range records {
			if r.SequenceNumber == token {
				startIdx = i + 1
				break
			}
		}
	}

	end := startIdx + limit
	if end > len(records) {
		end = len(records)
	}

	result := records[startIdx:end]
	nextToken := ""

	if end < len(records) {
		nextToken = result[len(result)-1].SequenceNumber
	}

	return &driver.StreamIterator{
		ShardID:   "lease-000",
		Records:   result,
		NextToken: nextToken,
	}
}

// TransactWriteItems executes puts and deletes atomically.
func (m *Mock) TransactWriteItems(
	_ context.Context, table string, puts []map[string]any, deletes []map[string]any,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	td, exists := m.tables[table]
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	m.applyTransactPuts(td, puts)
	m.applyTransactDeletes(td, deletes)

	return nil
}

func (m *Mock) applyTransactPuts(td *tableData, puts []map[string]any) {
	for _, item := range puts {
		key := itemKey(td.config, item)
		oldItem, hadOld := td.items.Get(key)
		item = maps.Clone(item)
		td.items.Set(key, item)
		m.recordStreamEvent(td, oldItem, item, hadOld)
	}
}

func (m *Mock) applyTransactDeletes(td *tableData, deletes []map[string]any) {
	for _, key := range deletes {
		k := itemKey(td.config, key)
		oldItem, hadOld := td.items.Get(k)
		td.items.Delete(k)

		if hadOld {
			m.recordStreamRemove(td, oldItem)
		}
	}
}

// isItemExpired checks if an item has expired based on TTL config.
// CosmosDB uses TTL in seconds relative to a _ts field or creation time.
func (m *Mock) isItemExpired(td *tableData, item map[string]any) bool {
	if !td.ttlConfig.Enabled {
		return false
	}

	ttlVal, ok := item[td.ttlConfig.AttributeName]
	if !ok {
		return false
	}

	ttlUnix := toUnixTimestamp(ttlVal)
	if ttlUnix <= 0 {
		return false
	}

	return m.opts.Clock.Now().Unix() > ttlUnix
}

func toUnixTimestamp(val any) int64 {
	switch v := val.(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	case int:
		return int64(v)
	default:
		parsed, err := strconv.ParseFloat(fmt.Sprintf("%v", v), 64)
		if err != nil {
			return 0
		}

		return int64(parsed)
	}
}

// recordStreamEvent records an INSERT or MODIFY change feed event. Caller must hold m.mu.
func (m *Mock) recordStreamEvent(td *tableData, oldItem, newItem map[string]any, hadOld bool) {
	if !td.streamConfig.Enabled {
		return
	}

	eventType := "INSERT"
	if hadOld {
		eventType = "MODIFY"
	}

	rec := m.buildStreamRecord(td, eventType, oldItem, newItem)
	td.streamRecords = appendFeedRecord(td.streamRecords, &rec)
}

// recordStreamRemove records a REMOVE change feed event. Caller must hold m.mu.
func (m *Mock) recordStreamRemove(td *tableData, oldItem map[string]any) {
	if !td.streamConfig.Enabled {
		return
	}

	rec := m.buildStreamRecord(td, "REMOVE", oldItem, nil)
	td.streamRecords = appendFeedRecord(td.streamRecords, &rec)
}

func (m *Mock) buildStreamRecord(
	td *tableData, eventType string, oldItem, newItem map[string]any,
) driver.StreamRecord {
	seq := td.seqCounter.Add(1)
	keys := extractKeys(td.config, oldItem, newItem)

	rec := driver.StreamRecord{
		EventID:        fmt.Sprintf("event-%d", seq),
		EventType:      eventType,
		Table:          td.config.Name,
		Keys:           keys,
		Timestamp:      m.opts.Clock.Now(),
		SequenceNumber: fmt.Sprintf("%d", seq),
	}

	applyViewType(&rec, td.streamConfig.ViewType, oldItem, newItem)

	return rec
}

func extractKeys(cfg driver.TableConfig, oldItem, newItem map[string]any) map[string]any {
	src := newItem
	if src == nil {
		src = oldItem
	}

	keys := map[string]any{cfg.PartitionKey: src[cfg.PartitionKey]}
	if cfg.SortKey != "" {
		keys[cfg.SortKey] = src[cfg.SortKey]
	}

	return keys
}

func applyViewType(rec *driver.StreamRecord, viewType string, oldItem, newItem map[string]any) {
	switch viewType {
	case ViewNewImage:
		rec.NewImage = copyItem(newItem)
	case ViewOldImage:
		rec.OldImage = copyItem(oldItem)
	case ViewNewAndOld:
		rec.NewImage = copyItem(newItem)
		rec.OldImage = copyItem(oldItem)
	case ViewKeysOnly:
	}
}

func copyItem(item map[string]any) map[string]any {
	if item == nil {
		return nil
	}

	cp := make(map[string]any, len(item))
	for k, v := range item {
		cp[k] = v
	}

	return cp
}

func appendFeedRecord(records []driver.StreamRecord, rec *driver.StreamRecord) []driver.StreamRecord {
	records = append(records, *rec)
	if len(records) > maxFeedRecords {
		records = records[len(records)-maxFeedRecords:]
	}

	return records
}

// CreateIndex creates a Global Secondary Index on a container.
func (m *Mock) CreateIndex(_ context.Context, table string, cfg driver.GSIConfig) (*driver.IndexInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	td, exists := m.tables[table]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	if cfg.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "index name must not be empty")
	}

	for _, gsi := range td.config.GSIs {
		if gsi.Name == cfg.Name {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "index %s already exists", cfg.Name)
		}
	}

	td.config.GSIs = append(td.config.GSIs, cfg)

	return &driver.IndexInfo{
		Name:         cfg.Name,
		PartitionKey: cfg.PartitionKey,
		SortKey:      cfg.SortKey,
		Status:       "ACTIVE",
	}, nil
}

// DeleteIndex removes a Global Secondary Index from a container.
func (m *Mock) DeleteIndex(_ context.Context, table, indexName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	td, exists := m.tables[table]
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	for i, gsi := range td.config.GSIs {
		if gsi.Name == indexName {
			td.config.GSIs = append(td.config.GSIs[:i], td.config.GSIs[i+1:]...)
			return nil
		}
	}

	return cerrors.Newf(cerrors.NotFound, "index %s not found", indexName)
}

// DescribeIndex returns information about a Global Secondary Index.
func (m *Mock) DescribeIndex(_ context.Context, table, indexName string) (*driver.IndexInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[table]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	for _, gsi := range td.config.GSIs {
		if gsi.Name == indexName {
			return &driver.IndexInfo{
				Name:         gsi.Name,
				PartitionKey: gsi.PartitionKey,
				SortKey:      gsi.SortKey,
				Status:       "ACTIVE",
			}, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "index %s not found", indexName)
}

// ListIndexes returns all Global Secondary Indexes for a container.
func (m *Mock) ListIndexes(_ context.Context, table string) ([]driver.IndexInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[table]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	indexes := make([]driver.IndexInfo, 0, len(td.config.GSIs))
	for _, gsi := range td.config.GSIs {
		indexes = append(indexes, driver.IndexInfo{
			Name:         gsi.Name,
			PartitionKey: gsi.PartitionKey,
			SortKey:      gsi.SortKey,
			Status:       "ACTIVE",
		})
	}

	return indexes, nil
}

// TagResource sets or replaces tag key/values on a container. Existing keys
// not present in tags are preserved; existing keys present in tags are overwritten.
func (m *Mock) TagResource(_ context.Context, table string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	td, exists := m.tables[table]
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	if td.tags == nil {
		td.tags = make(map[string]string, len(tags))
	}

	for k, v := range tags {
		td.tags[k] = v
	}

	return nil
}

// UntagResource removes the given tag keys from a container. Unknown keys are ignored.
func (m *Mock) UntagResource(_ context.Context, table string, tagKeys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	td, exists := m.tables[table]
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	for _, k := range tagKeys {
		delete(td.tags, k)
	}

	return nil
}

// ListTagsOfResource returns a copy of the tag map for a container.
func (m *Mock) ListTagsOfResource(_ context.Context, table string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[table]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "container %s not found", table)
	}

	out := make(map[string]string, len(td.tags))
	for k, v := range td.tags {
		out[k] = v
	}

	return out, nil
}
