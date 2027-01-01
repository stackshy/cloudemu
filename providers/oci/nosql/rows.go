package nosql

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Filter and key-condition operators.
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

// PutItem writes a row, replacing any row with the same primary key.
func (m *Mock) PutItem(ctx context.Context, table string, item map[string]any) error {
	m.mu.Lock()

	t, err := m.lookup("", table)
	if err != nil {
		m.mu.Unlock()
		return err
	}

	m.putRow(t, item, nil)
	m.mu.Unlock()

	m.emitMetric(ctx, "WriteUnits", 1, table)

	return nil
}

// putRow stores a row and stamps its TTL expiry on it: ttlDays when set,
// otherwise the table's. Callers must hold m.mu.
func (m *Mock) putRow(t *tableData, item map[string]any, ttlDays *int) map[string]any {
	stored := maps.Clone(item)
	delete(stored, ttlExpiryColumn)
	stored[rowVersionColumn] = idgen.UUID()

	if exp := m.expiryOf(t, ttlDays); exp > 0 {
		stored[ttlExpiryColumn] = exp
	}

	t.items.Set(itemKey(t, stored), stored)

	return stored
}

// expiryOf returns the Unix time a row written now expires at, or zero when
// neither the row nor the table sets a TTL.
func (m *Mock) expiryOf(t *tableData, ttlDays *int) int64 {
	days := t.Schema.TTL.Days
	if ttlDays != nil {
		days = *ttlDays
	}

	if days <= 0 {
		return 0
	}

	const hoursPerDay = 24

	return m.opts.Clock.Now().Add(time.Duration(days*hoursPerDay) * time.Hour).Unix()
}

// GetItem returns a row by primary key.
func (m *Mock) GetItem(ctx context.Context, table string, key map[string]any) (map[string]any, error) {
	m.mu.RLock()

	t, err := m.lookup("", table)
	if err != nil {
		m.mu.RUnlock()
		return nil, err
	}

	item, ok := t.items.Get(itemKey(t, key))
	expired := ok && m.expired(t, item)

	if ok && !expired {
		item = visible(item)
	}

	m.mu.RUnlock()

	if !ok || expired {
		return nil, cerrors.New(cerrors.NotFound, "row not found")
	}

	m.emitMetric(ctx, "ReadUnits", 1, table)

	return item, nil
}

// UpdateItem applies field-level updates to an existing row.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateItem(_ context.Context, input driver.UpdateItemInput) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, err := m.lookup("", input.Table)
	if err != nil {
		return nil, err
	}

	k := itemKey(t, input.Key)

	item, ok := t.items.Get(k)
	if !ok || m.expired(t, item) {
		return nil, cerrors.New(cerrors.NotFound, "row not found")
	}

	updated := maps.Clone(item)

	for _, a := range input.Actions {
		switch a.Action {
		case "SET":
			updated[a.Field] = a.Value
		case "REMOVE":
			delete(updated, a.Field)
		default:
			return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported update action %q", a.Action)
		}
	}

	updated[rowVersionColumn] = idgen.UUID()
	t.items.Set(k, updated)

	return visible(updated), nil
}

// DeleteItem removes a row by primary key. Deleting a row that is not there
// is not an error, matching OCI's DeleteRow.
func (m *Mock) DeleteItem(ctx context.Context, table string, key map[string]any) error {
	m.mu.Lock()

	t, err := m.lookup("", table)
	if err != nil {
		m.mu.Unlock()
		return err
	}

	t.items.Delete(itemKey(t, key))
	m.mu.Unlock()

	m.emitMetric(ctx, "WriteUnits", 1, table)

	return nil
}

// Query returns one page of the rows sharing a shard key value, in sort key
// order, optionally narrowed by a sort key condition and post-conditions. It
// reads only the page.
//
//nolint:gocritic // hugeParam: the driver interface fixes the signature.
func (m *Mock) Query(ctx context.Context, input driver.QueryInput) (*driver.QueryResult, error) {
	return m.readPage(ctx, input.Table, func(t *tableData) (*itemindex.Page, error) {
		view, skField, err := viewNamed(t, input.IndexName)
		if err != nil {
			return nil, err
		}

		pkField := view.Fields[0]

		return &itemindex.Page{
			View: view, Prefix: itemindex.Key(columnValue(t, pkField, input.KeyCondition.PartitionVal)),
			StartKey: input.ExclusiveStartKey, Token: input.PageToken, Desc: input.SortDescending, Limit: input.Limit,
			KeyFields: view.Fields,
			Keep: func(item map[string]any) bool {
				return !m.expired(t, item) && matchesKeyCondition(item, pkField, skField, &input.KeyCondition) &&
					matchesFilters(item, input.Filters)
			},
		}, nil
	})
}

// Scan returns one page of the rows in primary key order, narrowed by
// filters. It reads only the page.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Scan(ctx context.Context, input driver.ScanInput) (*driver.QueryResult, error) {
	return m.readPage(ctx, input.Table, func(t *tableData) (*itemindex.Page, error) {
		table := tableView(&t.Schema)

		return &itemindex.Page{
			View: table, StartKey: input.ExclusiveStartKey, Token: input.PageToken, Limit: input.Limit, KeyFields: table.Fields,
			Keep: func(item map[string]any) bool { return !m.expired(t, item) && matchesFilters(item, input.Filters) },
		}, nil
	})
}

// readPage reads the page that plan describes for a table and meters it.
func (m *Mock) readPage(ctx context.Context, table string, plan func(t *tableData) (*itemindex.Page, error)) (*driver.QueryResult, error) {
	res, err := m.readPageLocked(table, plan)
	if err != nil {
		return nil, err
	}

	m.emitMetric(ctx, "ReadUnits", float64(len(res.Items)), table)

	return res, nil
}

func (m *Mock) readPageLocked(table string, plan func(t *tableData) (*itemindex.Page, error)) (*driver.QueryResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	t, err := m.lookup("", table)
	if err != nil {
		return nil, err
	}

	page, err := plan(t)
	if err != nil {
		return nil, err
	}

	page.ItemKey = func(key map[string]any) string { return itemKey(t, key) }

	res, err := itemindex.Read(t.items, page)
	if err != nil {
		return nil, err
	}

	for i, item := range res.Items {
		res.Items[i] = visible(item)
	}

	return res, nil
}

// viewNamed returns the view a query names, "" for the table, and the column
// its sort condition applies to, "" when it has none. Callers must hold m.mu.
func viewNamed(t *tableData, indexName string) (view itemindex.View, skField string, err error) {
	if indexName == "" {
		return tableView(&t.Schema), sortKeyOf(&t.Schema), nil
	}

	for _, idx := range t.Indexes {
		if idx.Name == indexName {
			return indexView(t, idx), toGSIConfig(idx).SortKey, nil
		}
	}

	return view, "", cerrors.Newf(cerrors.NotFound, "index %q not found on table %q", indexName, t.Name)
}

// columnValue reads a string given for a column of another type as that
// type, the way the rows hold it.
func columnValue(t *tableData, column string, v any) any {
	raw, ok := v.(string)
	i := columnIndex(t, column)

	if !ok || i < 0 {
		return v
	}

	typed, err := parseTyped(&t.Schema.Columns[i], raw)
	if err != nil {
		return v
	}

	return typed
}

// tableView is a table in primary key order.
func tableView(s *driver.OCISchema) itemindex.View { return itemindex.View{Fields: s.PrimaryKey} }

// indexView is a secondary index in the order of its columns, then of the
// primary key.
func indexView(t *tableData, idx *driver.OCIIndex) itemindex.View {
	v := itemindex.View{Name: idx.Name, Sparse: true}
	for _, k := range idx.Keys {
		v.Fields = append(v.Fields, k.ColumnName)
	}

	v.Fields = append(v.Fields, t.Schema.PrimaryKey...)

	return v
}

// newItems returns the empty row store of a table, with a view for the table
// and each index.
func newItems(t *tableData, opts ...memstore.Option) *memstore.Store[map[string]any] {
	views := make([]itemindex.View, 0, 1+len(t.Indexes))
	views = append(views, tableView(&t.Schema))

	for _, idx := range t.Indexes {
		views = append(views, indexView(t, idx))
	}

	return itemindex.NewItems[map[string]any](views, opts...)
}

func matchesKeyCondition(item map[string]any, pkField, skField string, cond *driver.KeyCondition) bool {
	if fmt.Sprintf("%v", item[pkField]) != fmt.Sprintf("%v", cond.PartitionVal) {
		return false
	}

	if cond.SortOp == "" || skField == "" {
		return true
	}

	return compareOp(fmt.Sprintf("%v", item[skField]), cond.SortOp,
		fmt.Sprintf("%v", cond.SortVal), fmt.Sprintf("%v", cond.SortValEnd))
}

func matchesFilters(item map[string]any, filters []driver.ScanFilter) bool {
	for _, f := range filters {
		if !compareOp(fmt.Sprintf("%v", item[f.Field]), f.Op, fmt.Sprintf("%v", f.Value), "") {
			return false
		}
	}

	return true
}

// compareOp applies one comparison, ordering numerically when both sides parse
// as numbers and lexically otherwise. Equality is text equality: the portable
// driver carries no column types, so "5" and "5.0" cannot be told apart from a
// STRING pair that happens to look numeric. The OCI query endpoint, which does
// know the column type, compares numeric columns numerically — see rowMatches.
func compareOp(val, op, want, end string) bool {
	switch op {
	case OpEqual:
		return val == want
	case OpNotEqual:
		return val != want
	case OpContains:
		return strings.Contains(val, want)
	case OpBeginsWith:
		return strings.HasPrefix(val, want)
	case OpBetween:
		return compareStrings(val, want) >= 0 && compareStrings(val, end) <= 0
	}

	return compareOrdering(val, op, want)
}

// compareOrdering applies the four relational operators.
func compareOrdering(val, op, want string) bool {
	c := compareStrings(val, want)

	switch op {
	case OpLessThan:
		return c < 0
	case OpGreaterThan:
		return c > 0
	case OpLessEqual:
		return c <= 0
	case OpGreaterEqual:
		return c >= 0
	}

	return false
}

func compareStrings(a, b string) int {
	fa, errA := strconv.ParseFloat(a, 64)
	fb, errB := strconv.ParseFloat(b, 64)

	if errA == nil && errB == nil {
		switch {
		case fa < fb:
			return -1
		case fa > fb:
			return 1
		}

		return 0
	}

	return strings.Compare(a, b)
}

// BatchPutItems writes several rows.
func (m *Mock) BatchPutItems(_ context.Context, table string, items []map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, err := m.lookup("", table)
	if err != nil {
		return err
	}

	for _, item := range items {
		m.putRow(t, item, nil)
	}

	return nil
}

// BatchGetItems returns the rows present for the given keys, skipping the
// ones that are missing or expired.
func (m *Mock) BatchGetItems(_ context.Context, table string, keys []map[string]any) ([]map[string]any, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	t, err := m.lookup("", table)
	if err != nil {
		return nil, err
	}

	var out []map[string]any

	for _, key := range keys {
		item, ok := t.items.Get(itemKey(t, key))
		if !ok || m.expired(t, item) {
			continue
		}

		out = append(out, visible(item))
	}

	return out, nil
}

// TransactWriteItems applies puts and deletes together. Every CloudEmu
// mutation is synchronous and the whole batch runs under one lock, so the
// group is atomic with respect to other callers.
func (m *Mock) TransactWriteItems(
	_ context.Context, table string, puts []map[string]any, deletes []map[string]any,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, err := m.lookup("", table)
	if err != nil {
		return err
	}

	for _, item := range puts {
		m.putRow(t, item, nil)
	}

	for _, key := range deletes {
		t.items.Delete(itemKey(t, key))
	}

	return nil
}
