// Package tablestorage provides an in-memory mock implementation of the
// Azure Table Storage entity store, satisfying tablestorage/driver.TableStorage.
package tablestorage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	driver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

// Compile-time checks: Mock implements driver.TableStorage and saves its state.
var (
	_ driver.TableStorage    = (*Mock)(nil)
	_ snapshot.Snapshottable = (*Mock)(nil)
)

// timestampProp and etagProp are the reserved system properties Table Storage
// injects on read. They are never persisted from a caller-supplied entity.
const (
	timestampProp = "Timestamp"
	etagProp      = "odata.etag"

	// numSystemProps is how many system properties render adds (Timestamp, etag).
	numSystemProps = 2

	// odataTypeSuffix marks the "<name>@odata.type" companion property Azure uses
	// to annotate a value's EDM type (e.g. Amount@odata.type: "Edm.Int64").
	odataTypeSuffix = "@odata.type"

	// edmInt64 is the OData type for a 64-bit integer, which Azure encodes on the
	// wire as a JSON string alongside an odataTypeSuffix companion.
	edmInt64 = "Edm.Int64"

	// edmDouble marks a JSON number as floating point even when its value is
	// whole and its canonical JSON representation has no decimal point.
	edmDouble = "Edm.Double"
)

// storedEntity is one row plus its server-maintained system properties.
type storedEntity struct {
	props     driver.Entity
	timestamp time.Time
	etag      string
}

// tableData holds one table's entities, keyed by "partitionKey\x00rowKey".
type tableData struct {
	mu       sync.RWMutex
	entities map[string]*storedEntity
}

// Mock is an in-memory Table Storage backend.
type Mock struct {
	mu     sync.RWMutex
	tables map[string]*tableData
	opts   *config.Options

	tsMu   sync.Mutex
	lastTS time.Time
}

// New creates a new Table Storage mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		tables: make(map[string]*tableData),
		opts:   opts,
	}
}

func entityKey(partitionKey, rowKey string) string {
	return partitionKey + "\x00" + rowKey
}

// nextTimestamp returns a strictly increasing timestamp so every mutation
// produces a fresh, stable ETag even when the configured clock does not
// advance between calls (e.g. FakeClock in tests).
func (m *Mock) nextTimestamp() time.Time {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	now := m.opts.Clock.Now().UTC()
	if !now.After(m.lastTS) {
		now = m.lastTS.Add(time.Nanosecond)
	}

	m.lastTS = now

	return now
}

func makeETag(ts time.Time) string {
	return fmt.Sprintf("W/\"datetime'%s'\"", ts.Format(time.RFC3339Nano))
}

// CreateTable creates a new empty table.
func (m *Mock) CreateTable(_ context.Context, name string) error {
	if _, table := storagedriver.SplitAzureContainerKey(name); !storagedriver.ValidAzureTableName(table) {
		return errors.NewReason(errors.InvalidArgument, "InvalidResourceName", "The specified resource name contains invalid characters.")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.tables[name]; ok {
		return errors.Newf(errors.AlreadyExists, "table %q already exists", name)
	}

	m.tables[name] = &tableData{entities: make(map[string]*storedEntity)}

	return nil
}

// CheckTable returns ErrTableNotFound unless the table exists.
func (m *Mock) CheckTable(_ context.Context, name string) error {
	_, err := m.table(name)

	return err
}

// CheckTableACL refuses Get and Set Table ACL on a missing table.
func (m *Mock) CheckTableACL(_ context.Context, name string) error {
	if _, err := m.table(name); err != nil {
		return errors.NewReason(errors.NotFound, "TableNotFound", "The table specified does not exist.")
	}

	return nil
}

// DeleteTable removes a table and all its entities.
func (m *Mock) DeleteTable(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.tables[name]; !ok {
		return driver.ErrTableNotFound
	}

	delete(m.tables, name)

	return nil
}

// ListTables returns the names of all tables.
func (m *Mock) ListTables(_ context.Context) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	names := make([]string, 0, len(m.tables))
	for name := range m.tables {
		names = append(names, name)
	}

	sort.Strings(names)

	return names, nil
}

func (m *Mock) table(name string) (*tableData, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, ok := m.tables[name]
	if !ok {
		return nil, driver.ErrTableNotFound
	}

	return td, nil
}

// InsertEntity adds a new entity. It fails if an entity with the same
// PartitionKey/RowKey already exists.
func (m *Mock) InsertEntity(
	_ context.Context, table, partitionKey, rowKey string, entity driver.Entity,
) (string, error) {
	if partitionKey == "" || rowKey == "" {
		return "", errors.New(errors.InvalidArgument, "PartitionKey and RowKey are required")
	}

	td, err := m.table(table)
	if err != nil {
		return "", err
	}

	td.mu.Lock()
	defer td.mu.Unlock()

	return m.insertLocked(td, partitionKey, rowKey, entity)
}

// insertLocked inserts one entity; td.mu must be held.
func (m *Mock) insertLocked(td *tableData, partitionKey, rowKey string, entity driver.Entity) (string, error) {
	key := entityKey(partitionKey, rowKey)
	if _, ok := td.entities[key]; ok {
		return "", errors.Newf(errors.AlreadyExists, "entity (%q,%q) already exists", partitionKey, rowKey)
	}

	ts := m.nextTimestamp()
	se := &storedEntity{props: sanitize(entity), timestamp: ts, etag: makeETag(ts)}
	td.entities[key] = se

	return se.etag, nil
}

// GetEntity returns the entity addressed by partitionKey/rowKey, including its
// system Timestamp and odata.etag properties.
func (m *Mock) GetEntity(_ context.Context, table, partitionKey, rowKey string) (driver.Entity, error) {
	td, err := m.table(table)
	if err != nil {
		return nil, err
	}

	td.mu.RLock()
	defer td.mu.RUnlock()

	se, ok := td.entities[entityKey(partitionKey, rowKey)]
	if !ok {
		return nil, errors.Newf(errors.NotFound, "entity (%q,%q) not found", partitionKey, rowKey)
	}

	return se.render(), nil
}

// UpdateEntity merges or replaces an existing entity, honoring the If-Match
// precondition (empty or "*" is unconditional; a specific ETag must match).
func (m *Mock) UpdateEntity(
	_ context.Context, table, partitionKey, rowKey string, entity driver.Entity, mode driver.UpdateMode, ifMatch string,
) (string, error) {
	td, err := m.table(table)
	if err != nil {
		return "", err
	}

	td.mu.Lock()
	defer td.mu.Unlock()

	return m.updateLocked(td, partitionKey, rowKey, entity, mode, ifMatch)
}

// updateLocked updates one existing entity; td.mu must be held.
func (m *Mock) updateLocked(
	td *tableData, partitionKey, rowKey string, entity driver.Entity, mode driver.UpdateMode, ifMatch string,
) (string, error) {
	key := entityKey(partitionKey, rowKey)

	existing, ok := td.entities[key]
	if !ok {
		return "", errors.Newf(errors.NotFound, "entity (%q,%q) not found", partitionKey, rowKey)
	}

	if err := checkIfMatch(existing.etag, ifMatch); err != nil {
		return "", err
	}

	ts := m.nextTimestamp()

	if mode == driver.UpdateModeReplace {
		existing.props = sanitize(entity)
	} else {
		incoming := sanitize(entity)
		for k, v := range incoming {
			existing.props[k] = v

			if !strings.HasSuffix(k, odataTypeSuffix) {
				if _, hasType := incoming[k+odataTypeSuffix]; !hasType {
					switch v.(type) {
					case int64:
						existing.props[k+odataTypeSuffix] = edmInt64
					case time.Time:
						existing.props[k+odataTypeSuffix] = "Edm.DateTime"
					case []byte:
						existing.props[k+odataTypeSuffix] = "Edm.Binary"
					default:
						delete(existing.props, k+odataTypeSuffix)
					}
				}
			}
		}
	}

	existing.timestamp = ts
	existing.etag = makeETag(ts)

	return existing.etag, nil
}

// DeleteEntity removes an entity, honoring the If-Match precondition.
func (m *Mock) DeleteEntity(_ context.Context, table, partitionKey, rowKey, ifMatch string) error {
	if err := requireDeleteIfMatch(ifMatch); err != nil {
		return err
	}

	td, err := m.table(table)
	if err != nil {
		return err
	}

	td.mu.Lock()
	defer td.mu.Unlock()

	return deleteLocked(td, partitionKey, rowKey, ifMatch)
}

// deleteLocked deletes one entity; td.mu must be held.
func deleteLocked(td *tableData, partitionKey, rowKey, ifMatch string) error {
	key := entityKey(partitionKey, rowKey)

	existing, ok := td.entities[key]
	if !ok {
		return errors.Newf(errors.NotFound, "entity (%q,%q) not found", partitionKey, rowKey)
	}

	if err := checkIfMatch(existing.etag, ifMatch); err != nil {
		return err
	}

	delete(td.entities, key)

	return nil
}

// requireDeleteIfMatch rejects an unconditional delete. Azure requires an
// If-Match header; "*" is the explicit wildcard for an unconditional delete.
func requireDeleteIfMatch(ifMatch string) error {
	if ifMatch == "" {
		return errors.New(errors.InvalidArgument, "the If-Match header is required for Delete Entity")
	}

	return nil
}

// checkIfMatch enforces an If-Match precondition. An empty or "*" value matches
// unconditionally; any other value must equal the current ETag or the operation
// fails with 412 UpdateConditionNotSatisfied.
func checkIfMatch(currentETag, ifMatch string) error {
	if ifMatch == "" || ifMatch == driver.MatchAny {
		return nil
	}

	if ifMatch != currentETag {
		return errors.New(errors.Aborted, "the update condition specified in the request was not satisfied")
	}

	return nil
}

// render returns a caller-owned copy of the entity with system properties.
func (se *storedEntity) render() driver.Entity {
	out := make(driver.Entity, len(se.props)+numSystemProps)
	for k, v := range se.props {
		out[k] = v
	}

	out[timestampProp] = se.timestamp.Format(time.RFC3339Nano)
	out[etagProp] = se.etag

	return out
}

// sanitize copies caller properties, dropping reserved system keys and null
// values (along with any @odata.type companion for a null property) so they are
// never persisted into the store.
func sanitize(e driver.Entity) driver.Entity {
	out := make(driver.Entity, len(e))

	for k, v := range e {
		if v == nil {
			continue
		}

		switch k {
		case timestampProp, etagProp, "odata.metadata", "odata.editLink", "odata.id", "odata.type":
			continue
		default:
			out[k] = v
		}
	}

	for k := range out {
		if base, ok := strings.CutSuffix(k, odataTypeSuffix); ok {
			if v, wasSet := e[base]; wasSet && v == nil {
				delete(out, k)
			}
		}
	}

	coerceEDMTypes(out)

	return out
}

// coerceEDMTypes converts wire-encoded typed properties into native Go values so
// $filter comparisons operate on numbers rather than strings. Azure encodes an
// Edm.Int64 as a JSON string with an "<name>@odata.type" companion; we parse it
// to int64 and keep the companion so reads re-emit the type annotation.
func coerceEDMTypes(e driver.Entity) {
	for k, v := range e {
		edmType, _ := e[k+odataTypeSuffix].(string)

		switch edmType {
		case edmInt64:
			s, ok := v.(string)
			if !ok {
				continue
			}

			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				e[k] = n
			}
		case edmDouble:
			if n, ok := edmDoubleValue(v); ok {
				e[k] = n
			}
		}
	}
}

func edmDoubleValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := strconv.ParseFloat(n.String(), 64)

		return f, err == nil
	default:
		return 0, false
	}
}

// QueryEntities returns a page of entities matching opts, ordered by
// (PartitionKey, RowKey), honoring the OData $filter, a partition or key restriction,
// $top, $select and a continuation position.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) QueryEntities(
	_ context.Context, table string, opts driver.QueryOptions,
) (driver.QueryResult, error) {
	td, err := m.table(table)
	if err != nil {
		return driver.QueryResult{}, err
	}

	pred, err := parseFilter(opts.Filter)
	if err != nil {
		return driver.QueryResult{}, err
	}

	td.mu.RLock()
	ordered := td.sortedEntities()
	td.mu.RUnlock()

	return page(ordered, &opts, pred), nil
}

// sortedEntities returns the table's entities ordered by (PartitionKey,
// RowKey). td.mu must be held.
func (td *tableData) sortedEntities() []*storedEntity {
	out := make([]*storedEntity, 0, len(td.entities))
	for _, se := range td.entities {
		out = append(out, se)
	}

	sort.Slice(out, func(i, j int) bool {
		pi, pj := asString(out[i].props["PartitionKey"]), asString(out[j].props["PartitionKey"])
		if pi != pj {
			return pi < pj
		}

		return asString(out[i].props["RowKey"]) < asString(out[j].props["RowKey"])
	})

	return out
}

const maxQueryPageSize = 1000

// page applies partition restriction, filter, continuation, $top and $select
// to the ordered entities, returning one result page.
func page(ordered []*storedEntity, opts *driver.QueryOptions, pred predicate) driver.QueryResult {
	limit := opts.Top
	if limit <= 0 || limit > maxQueryPageSize {
		limit = maxQueryPageSize
	}

	var res driver.QueryResult

	for _, se := range ordered {
		pk := asString(se.props["PartitionKey"])
		rk := asString(se.props["RowKey"])

		if !inScope(opts, pk, rk) {
			continue
		}

		if !afterContinuation(pk, rk, opts.NextPartitionKey, opts.NextRowKey) {
			continue
		}

		if pred != nil && !pred(se.render()) {
			continue
		}

		if len(res.Entities) == limit {
			res.NextPartitionKey = pk
			res.NextRowKey = rk

			return res
		}

		res.Entities = append(res.Entities, driver.ProjectEntity(se.render(), opts.Select))
	}

	return res
}

// inScope reports whether opts asks for the entity with these keys at all.
func inScope(opts *driver.QueryOptions, pk, rk string) bool {
	if opts.PartitionKey != "" && pk != opts.PartitionKey {
		return false
	}

	return opts.Within == nil || opts.Within.Contains(pk, rk)
}

// afterContinuation reports whether (pk, rk) sorts at or after the continuation
// position. An empty continuation admits everything.
func afterContinuation(pk, rk, nextPK, nextRK string) bool {
	if nextPK == "" && nextRK == "" {
		return true
	}

	if pk != nextPK {
		return pk > nextPK
	}

	return rk >= nextRK
}

// maxBatchOps is the Table service limit of operations per change set.
const maxBatchOps = 100

// ApplyBatch atomically applies an entity group transaction.
func (m *Mock) ApplyBatch(_ context.Context, table string, ops []driver.BatchOp) ([]driver.BatchResult, error) {
	if len(ops) == 0 {
		return nil, errors.New(errors.InvalidArgument, "empty change set")
	}

	if len(ops) > maxBatchOps {
		return nil, errors.New(errors.InvalidArgument, "change set exceeds 100 operations")
	}

	if err := checkBatchEntities(ops); err != nil {
		return nil, err
	}

	if err := checkBatchDeleteIfMatch(ops); err != nil {
		return nil, err
	}

	td, err := m.table(table)
	if err != nil {
		return nil, err
	}

	td.mu.Lock()
	defer td.mu.Unlock()

	// Snapshot for rollback: shallow-copy the map and deep-copy touched rows.
	snapshot := make(map[string]*storedEntity, len(td.entities))
	for k, v := range td.entities {
		snapshot[k] = v.clone()
	}

	results := make([]driver.BatchResult, len(ops))

	for i := range ops {
		etag, opErr := m.applyOp(td, &ops[i])
		if opErr != nil {
			td.entities = snapshot

			return nil, errors.WithDetail(opErr, driver.BatchFailure{Index: i})
		}

		results[i] = driver.BatchResult{ETag: etag}
	}

	return results, nil
}

// checkBatchEntities enforces the rules of an entity group transaction: every op
// targets the same partition, and an entity appears at most once.
// https://learn.microsoft.com/en-us/rest/api/storageservices/performing-entity-group-transactions
func checkBatchEntities(ops []driver.BatchOp) error {
	seen := make(map[string]struct{}, len(ops))

	for i := range ops {
		if ops[i].PartitionKey != ops[0].PartitionKey {
			return errors.NewReason(errors.InvalidArgument, driver.ReasonBatchPartitions,
				"all commands in a batch transaction must operate on the same partition key")
		}

		if _, dup := seen[ops[i].RowKey]; dup {
			return errors.NewReason(errors.InvalidArgument, driver.ReasonBatchDuplicate,
				"an entity can appear only once in a batch transaction")
		}

		seen[ops[i].RowKey] = struct{}{}
	}

	return nil
}

// checkBatchDeleteIfMatch rejects a change set whose delete omits If-Match. The
// returned BatchFailure identifies the offending operation before any op runs.
func checkBatchDeleteIfMatch(ops []driver.BatchOp) error {
	for i := range ops {
		if ops[i].Type != driver.BatchDelete {
			continue
		}

		if err := requireDeleteIfMatch(ops[i].IfMatch); err != nil {
			return errors.WithDetail(err, driver.BatchFailure{Index: i})
		}
	}

	return nil
}

// applyOp applies a single batch op; td.mu must be held.
func (m *Mock) applyOp(td *tableData, op *driver.BatchOp) (string, error) {
	switch op.Type {
	case driver.BatchInsert:
		return m.insertLocked(td, op.PartitionKey, op.RowKey, op.Entity)
	case driver.BatchUpsertReplace:
		return m.upsertLocked(td, op, driver.UpdateModeReplace)
	case driver.BatchUpsertMerge:
		return m.upsertLocked(td, op, driver.UpdateModeMerge)
	case driver.BatchUpdateReplace:
		return m.updateLocked(td, op.PartitionKey, op.RowKey, op.Entity, driver.UpdateModeReplace, op.IfMatch)
	case driver.BatchUpdateMerge:
		return m.updateLocked(td, op.PartitionKey, op.RowKey, op.Entity, driver.UpdateModeMerge, op.IfMatch)
	case driver.BatchDelete:
		return "", deleteLocked(td, op.PartitionKey, op.RowKey, op.IfMatch)
	default:
		return "", errors.New(errors.InvalidArgument, "unsupported batch operation")
	}
}

// upsertLocked inserts the entity if absent, otherwise updates it; td.mu held.
func (m *Mock) upsertLocked(td *tableData, op *driver.BatchOp, mode driver.UpdateMode) (string, error) {
	if _, ok := td.entities[entityKey(op.PartitionKey, op.RowKey)]; !ok {
		return m.insertLocked(td, op.PartitionKey, op.RowKey, op.Entity)
	}

	return m.updateLocked(td, op.PartitionKey, op.RowKey, op.Entity, mode, "")
}

func (se *storedEntity) clone() *storedEntity {
	props := make(driver.Entity, len(se.props))
	for k, v := range se.props {
		props[k] = v
	}

	return &storedEntity{props: props, timestamp: se.timestamp, etag: se.etag}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

// tableStorageSnapshot is the full state of the Table Storage mock. LastTS
// travels with it so an entity written after a restore gets a later Timestamp,
// and so a new etag, than every earlier one, whatever the clock says.
type tableStorageSnapshot struct {
	Tables map[string]tableSnapshot `json:"tables,omitempty"`
	LastTS time.Time                `json:"lastTs"`
}

type tableSnapshot struct {
	Entities map[string]entitySnapshot `json:"entities,omitempty"` // by entityKey
}

type entitySnapshot struct {
	Properties map[string]json.RawMessage `json:"properties"`
	// Types names the Go type of each property a plain JSON decode would
	// change, such as an Edm.Int64 beyond the integers a float64 holds.
	Types     map[string]string `json:"types,omitempty"`
	Timestamp time.Time         `json:"timestamp"`
	ETag      string            `json:"etag"`
}

// Types an entitySnapshot names.
const (
	typeInt   = "int"
	typeInt32 = "int32"
	typeInt64 = "int64"
	typeTime  = "time"
	typeBytes = "bytes"
)

// Snapshot captures every table and its entities. IncludeBodies is unused: an
// entity is a row, not an object body.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	snap := tableStorageSnapshot{Tables: make(map[string]tableSnapshot, len(m.tables))}

	for name, td := range m.tables {
		ts, err := td.snapshot()
		if err != nil {
			return nil, fmt.Errorf("tablestorage: snapshot table %s: %w", name, err)
		}

		snap.Tables[name] = ts
	}

	// Read last, so it is no earlier than the Timestamp of any saved entity.
	m.tsMu.Lock()
	snap.LastTS = m.lastTS
	m.tsMu.Unlock()

	return snapshot.Encoded(snap)
}

// Restore rebuilds every table with the same entities, Timestamps and etags.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap tableStorageSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("tablestorage: parse snapshot: %w", err)
	}

	tables := make(map[string]*tableData, len(snap.Tables))

	for name, ts := range snap.Tables {
		td, err := ts.restore()
		if err != nil {
			return fmt.Errorf("tablestorage: restore table %s: %w", name, err)
		}

		tables[name] = td
	}

	m.tsMu.Lock()
	m.lastTS = snap.LastTS
	m.tsMu.Unlock()

	m.mu.Lock()
	m.tables = tables
	m.mu.Unlock()

	return nil
}

func (td *tableData) snapshot() (tableSnapshot, error) {
	td.mu.RLock()
	defer td.mu.RUnlock()

	out := tableSnapshot{Entities: make(map[string]entitySnapshot, len(td.entities))}

	for key, se := range td.entities {
		es := entitySnapshot{
			Properties: make(map[string]json.RawMessage, len(se.props)), Types: map[string]string{},
			Timestamp: se.timestamp, ETag: se.etag,
		}

		for name, v := range se.props {
			raw, err := json.Marshal(v)
			if err != nil {
				return tableSnapshot{}, fmt.Errorf("property %s: %w", name, err)
			}

			es.Properties[name] = raw

			if t := typeOf(v); t != "" {
				es.Types[name] = t
			}
		}

		out.Entities[key] = es
	}

	return out, nil
}

func (ts tableSnapshot) restore() (*tableData, error) {
	td := &tableData{entities: make(map[string]*storedEntity, len(ts.Entities))}

	for key, es := range ts.Entities {
		props := make(driver.Entity, len(es.Properties))

		for name, raw := range es.Properties {
			v, err := decodeProperty(es.Types[name], raw)
			if err != nil {
				return nil, fmt.Errorf("property %s: %w", name, err)
			}

			props[name] = v
		}

		td.entities[key] = &storedEntity{props: props, timestamp: es.Timestamp, etag: es.ETag}
	}

	return td, nil
}

// typeOf names the type of a property value, or "" when JSON keeps it.
func typeOf(v any) string {
	switch v.(type) {
	case int:
		return typeInt
	case int32:
		return typeInt32
	case int64:
		return typeInt64
	case time.Time:
		return typeTime
	case []byte:
		return typeBytes
	default:
		return ""
	}
}

func decodeProperty(typ string, raw json.RawMessage) (any, error) {
	switch typ {
	case typeInt:
		return decodeAs[int](raw)
	case typeInt32:
		return decodeAs[int32](raw)
	case typeInt64:
		return decodeAs[int64](raw)
	case typeTime:
		return decodeAs[time.Time](raw)
	case typeBytes:
		return decodeAs[[]byte](raw)
	default:
		return decodeAs[any](raw)
	}
}

func decodeAs[T any](raw json.RawMessage) (any, error) {
	var v T
	err := json.Unmarshal(raw, &v)

	return v, err
}
