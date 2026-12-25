package dynamodb

import (
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// defaultPageLimit is the page size of a Query or Scan without a Limit.
const defaultPageLimit = 100

// Query reads one page of a partition of the table or of a secondary index,
// in sort key order (reversed for SortDescending), from the table's order
// index: it seeks to the partition, or to ExclusiveStartKey, and reads only
// the page.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Query(ctx context.Context, input driver.QueryInput) (*driver.QueryResult, error) {
	return m.readTable(ctx, input.Table, opQuery, func(td *tableData) (*driver.QueryResult, error) {
		return m.query(td, td.order, &input)
	})
}

// readTable runs one Query or Scan page on the named table and meters it.
func (m *Mock) readTable(
	ctx context.Context, table, op string, read func(td *tableData) (*driver.QueryResult, error),
) (*driver.QueryResult, error) {
	start := m.opts.Clock.Now()

	m.mu.RLock()
	td, exists := m.tables[table]
	m.mu.RUnlock()

	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "table %s not found", table)
	}

	result, err := read(td)
	if err != nil {
		return nil, err
	}

	m.emitReadMetrics(ctx, table, op, float64(len(result.Items)), len(result.Items), start)

	return result, nil
}

// query runs a Query over idx, the table's order index.
func (m *Mock) query(td *tableData, idx orderIndex, input *driver.QueryInput) (*driver.QueryResult, error) {
	node, err := prepareQuery(input)
	if err != nil {
		return nil, err
	}

	pkField, skField, err := resolveKeyFields(td, input.IndexName)
	if err != nil {
		return nil, err
	}

	view := indexNamed(&td.config, input.IndexName)
	partition := view.partition(input.KeyCondition.PartitionVal)

	from, err := pageStart(td, view, partition, input.PageToken, input.ExclusiveStartKey, input.SortDescending)
	if err != nil {
		return nil, err
	}

	// The continuation key carries the table keys, plus the index keys for an
	// index query, like the real service.
	keyFields := []string{td.config.PartitionKey, td.config.SortKey}
	if input.IndexName != "" {
		keyFields = append(keyFields, pkField, skField)
	}

	// Page the key-matched items first. AWS reads up to Limit items and only
	// then applies the FilterExpression, so LastEvaluatedKey points at the
	// last item read whenever more key-matched items remain, even if the
	// filter drops every item of the page.
	result := readPage(td, idx, &pageRead{
		view: view, prefix: partition, from: from, desc: input.SortDescending, limit: input.Limit,
		keyFields: keyFields, token: len(input.ExclusiveStartKey) == 0,
		keep: func(it map[string]any) bool {
			return !m.isItemExpired(td, it) && matchesKeyCondition(it, pkField, skField, input)
		},
	})

	return result, finishPage(result, node, input.Filters, td.config, input.IndexName, input.ProjectionRequested)
}

// finishPage applies the FilterExpression (or legacy Filters) to the items a
// page read and trims them to the index projection. ScannedCount is the
// number of items read, before the filter.
//
// A GSI only exposes the index's projected attributes; an LSI with no
// ProjectionExpression defaults to ALL_PROJECTED_ATTRIBUTES. When one is
// supplied, an LSI can fetch non-projected base-table attributes, so the
// full base item is left for the wire layer.
//
//nolint:gocritic // hugeParam: the table config is read where it lives.
func finishPage(result *driver.QueryResult, node expr.Node, legacy []driver.ScanFilter, cfg driver.TableConfig,
	indexName string, projectionRequested bool,
) error {
	result.ScannedCount = len(result.Items)

	if err := applyFilter(node, legacy, result); err != nil {
		return err
	}

	if attrs, filtered := indexProjection(cfg, indexName, projectionRequested); filtered {
		for i, it := range result.Items {
			result.Items[i] = projectToIndex(it, attrs)
		}
	}

	return nil
}

// pageRead is one page to read from the order index: the entries of view
// under prefix, after (or, descending, before) the entry from, keeping the
// items keep accepts, up to limit items (100 when zero or less). keyFields
// shape LastEvaluatedKey; token asks for a NextPageToken too.
type pageRead struct {
	view      indexDef
	prefix    string
	from      string
	desc      bool
	limit     int
	keyFields []string
	token     bool
	keep      func(map[string]any) bool
}

// item returns the item an entry names when the page keeps it. An entry
// whose item went or moved since the entry was read is skipped: the item's
// current entry is where it belongs.
func (r *pageRead) item(td *tableData, entry, key string) (map[string]any, bool) {
	it, ok := td.items.Get(key)
	if !ok {
		return nil, false
	}

	if cur, in := r.view.entry(it); !in || cur != entry || !r.keep(it) {
		return nil, false
	}

	return it, true
}

// readPage reads one page. It visits the entries in order and stops after
// the first item past a full page, which only tells it that another page
// follows.
func readPage(td *tableData, idx orderIndex, r *pageRead) *driver.QueryResult {
	limit := r.limit
	if limit <= 0 {
		limit = defaultPageLimit
	}

	var (
		items []map[string]any
		last  string
		more  bool
	)

	visit := func(entry, key string) bool {
		if !strings.HasPrefix(entry, r.prefix) {
			return false
		}

		it, ok := r.item(td, entry, key)

		switch {
		case !ok:
			return true
		case len(items) == limit:
			more = true

			return false
		}

		items, last = append(items, maps.Clone(it)), entry

		return true
	}

	if r.desc {
		idx.RangeBefore(r.from, limit+1, visit)
	} else {
		idx.RangeFrom(r.from, limit+1, visit)
	}

	res := &driver.QueryResult{Items: items, Count: len(items)}
	if more {
		res.LastEvaluatedKey = driver.KeyAttributes(items[len(items)-1], r.keyFields...)

		if r.token {
			res.NextPageToken = pagination.EncodeKey(last)
		}
	}

	return res
}

// pageStart returns the entry a page starts after (before, descending):
// ExclusiveStartKey's entry, the entry a page token carries, or the edge of
// the partition prefix. A start outside the prefix is invalid.
func pageStart(td *tableData, view indexDef, prefix, token string, startKey map[string]any, desc bool) (string, error) {
	if len(startKey) > 0 {
		entry, ok := startEntry(td, view, startKey)
		if !ok || !strings.HasPrefix(entry, prefix) {
			return "", cerrors.New(cerrors.InvalidArgument, "invalid ExclusiveStartKey")
		}

		return entry, nil
	}

	if token != "" {
		entry, err := pagination.DecodeKey(token)
		if err != nil || !strings.HasPrefix(entry, prefix) {
			return "", cerrors.New(cerrors.InvalidArgument, "invalid page token")
		}

		return entry, nil
	}

	if desc {
		// Every entry of the prefix goes on with a tag byte, all below 0xFF.
		return prefix + "\xff", nil
	}

	return prefix, nil
}

// startEntry returns the view's entry for an ExclusiveStartKey. A key that
// holds every attribute of the entry gives it directly, so the item it names
// need not exist any more; a key with only the table keys gives the entry of
// the item it names.
func startEntry(td *tableData, view indexDef, startKey map[string]any) (string, bool) {
	if hasAll(startKey, view.fields) {
		return view.name + indexSep + orderKeyOf(startKey, view.fields...), true
	}

	if !hasAll(startKey, []string{td.config.PartitionKey, td.config.SortKey}) {
		return "", false
	}

	it, ok := td.items.Get(itemKey(td.config, startKey))
	if !ok {
		return "", false
	}

	return view.entry(it)
}

// hasAll reports whether key holds every named attribute; an empty name is
// a key the table does not define.
func hasAll(key map[string]any, names []string) bool {
	for _, n := range names {
		if _, ok := key[n]; n != "" && !ok {
			return false
		}
	}

	return true
}

// An order key encodes key attribute values so that comparing two encodings
// byte by byte orders them as DynamoDB orders the values: numbers by value,
// strings by their UTF-8 bytes and binaries by their bytes, both unsigned.
// Each value's encoding ends itself, so the encodings of a partition key and
// a sort key placed one after the other order by the first and then the
// second. Numbers sort before strings, as they did when Query sorted the
// matched items; a missing value (an index key an item lacks) sorts after
// strings.
const (
	tagNegative byte = 0x10
	tagZero     byte = 0x11
	tagPositive byte = 0x12
	tagString   byte = 0x20
	tagMissing  byte = 0x30
	tagBinary   byte = 0x40
	tagOther    byte = 0x50
)

// exponentBias shifts a number's decimal exponent into an unsigned 32-bit
// field; maxExponent bounds the exponents the field holds.
const (
	exponentBias = 1 << 31
	maxExponent  = 1 << 30
)

// Byte marks of the encoding. A zero byte of a string or binary is followed
// by zeroEscape, and the value ends with rawEnd, which sorts below an escaped
// zero byte. The digits of a positive number end with positiveEnd and those
// of a negative number with negativeEnd, so a longer positive number sorts
// higher and a longer negative one lower.
const (
	zeroEscape  byte = 0xff
	rawEnd           = "\x00\x01"
	positiveEnd byte = 0x00
	negativeEnd byte = 0xff
)

// appendOrderKey appends the order key of one value: a key attribute value
// (a number, a string or a binary), or nil for a missing one. Any other type
// cannot be a key; it encodes after binaries, by its formatted text, so the
// order stays total.
func appendOrderKey(b []byte, v any) []byte {
	switch t := v.(type) {
	case nil:
		return append(b, tagMissing)
	case string:
		return appendEscaped(append(b, tagString), []byte(t))
	case []byte:
		return appendEscaped(append(b, tagBinary), t)
	}

	if s, ok := numberText(v); ok {
		if out, ok := appendNumber(b, s); ok {
			return out
		}
	}

	return appendEscaped(append(b, tagOther), []byte(fmt.Sprintf("%v", v)))
}

// orderKeyOf returns the order key of the named attributes of item, in order.
// An empty name stands for a key the table or index does not define and
// encodes as missing, so every order key has a sort key part.
func orderKeyOf(item map[string]any, names ...string) string {
	var b []byte

	for _, n := range names {
		if n == "" {
			b = append(b, tagMissing)

			continue
		}

		b = appendOrderKey(b, item[n])
	}

	return string(b)
}

// appendEscaped appends raw bytes so that no encoding is a prefix of a
// longer one: a zero byte becomes 0x00 0xFF and the value ends with 0x00
// 0x01, which sorts below every escaped byte.
func appendEscaped(b, raw []byte) []byte {
	for _, c := range raw {
		b = append(b, c)
		if c == 0 {
			b = append(b, zeroEscape)
		}
	}

	return append(b, rawEnd...)
}

// numberText returns the decimal text of a number: an expr.Number as it is,
// a Go number formatted exactly. Other types report false.
func numberText(v any) (string, bool) {
	switch n := v.(type) {
	case expr.Number:
		return string(n), true
	case float64:
		return strconv.FormatFloat(n, 'g', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(n), 'g', -1, 32), true
	case int:
		return strconv.Itoa(n), true
	case int32:
		return strconv.FormatInt(int64(n), 10), true
	case int64:
		return strconv.FormatInt(n, 10), true
	case uint:
		return strconv.FormatUint(uint64(n), 10), true
	case uint32:
		return strconv.FormatUint(uint64(n), 10), true
	case uint64:
		return strconv.FormatUint(n, 10), true
	}

	return "", false
}

// appendNumber appends a decimal number as 0.d1d2...dn x 10^e: a sign tag,
// then for a positive number the biased exponent and the digits ended by
// 0x00, and for a negative one both inverted and the digits ended by 0xFF,
// so a larger magnitude sorts lower. Zero is the tag alone. Text that is not
// a decimal number reports false.
func appendNumber(b []byte, s string) ([]byte, bool) {
	neg, digits, exp, ok := decimalParts(s)
	if !ok {
		return b, false
	}

	if len(digits) == 0 {
		return append(b, tagZero), true
	}

	if !neg {
		b = binary.BigEndian.AppendUint32(append(b, tagPositive), uint32(exponentBias+exp)) //nolint:gosec // |exp| <= maxExponent
		b = append(b, digits...)

		return append(b, positiveEnd), true
	}

	b = binary.BigEndian.AppendUint32(append(b, tagNegative), uint32(exponentBias-exp)) //nolint:gosec // |exp| <= maxExponent
	for _, d := range digits {
		b = append(b, '0'+'9'-d)
	}

	return append(b, negativeEnd), true
}

// decimalParts splits decimal text into its sign, its significant digits
// (no leading or trailing zeros; none for zero) and the exponent e that
// makes the value 0.digits x 10^e, which stays within maxExponent.
func decimalParts(s string) (neg bool, digits []byte, exp int64, ok bool) {
	neg, s = cutSign(s)

	mantissa, e10, ok := cutExponent(s)
	if !ok {
		return false, nil, 0, false
	}

	whole, frac, _ := strings.Cut(mantissa, ".")
	if whole+frac == "" || strings.Trim(whole+frac, "0123456789") != "" {
		return false, nil, 0, false
	}

	digits, point := significant(whole+frac, int64(len(whole)))

	exp = point + e10
	if len(digits) > 0 && (exp < -maxExponent || exp > maxExponent) {
		return false, nil, 0, false
	}

	return neg, digits, exp, true
}

// cutSign removes a leading sign and reports whether it was a minus.
func cutSign(s string) (neg bool, rest string) {
	switch {
	case strings.HasPrefix(s, "-"):
		return true, s[1:]
	case strings.HasPrefix(s, "+"):
		return false, s[1:]
	}

	return false, s
}

// cutExponent splits off a decimal exponent ("e" or "E" and an integer
// within maxExponent).
func cutExponent(s string) (mantissa string, e10 int64, ok bool) {
	mantissa, power, hasPower := strings.Cut(strings.ToLower(s), "e")
	if !hasPower {
		return mantissa, 0, true
	}

	p, err := strconv.ParseInt(power, 10, 64)
	if err != nil || p < -maxExponent || p > maxExponent {
		return "", 0, false
	}

	return mantissa, p, true
}

// significant trims the leading and trailing zeros of a digit string whose
// decimal point follows digit number point, and moves the point to match.
func significant(all string, point int64) (digits []byte, at int64) {
	for all != "" && all[0] == '0' {
		all, point = all[1:], point-1
	}

	return []byte(strings.TrimRight(all, "0")), point
}

// indexSep ends the index name at the start of an order index entry. Index
// names never hold a zero byte, so it also keeps one index's entries apart
// from another's.
const indexSep = "\x00"

// orderIndex is what a Query or Scan page reads: the entries of a table's
// order index (tableData.order) in key order or in reverse.
type orderIndex interface {
	RangeFrom(after string, chunk int, fn func(entry, itemKey string) bool)
	RangeBefore(before string, chunk int, fn func(entry, itemKey string) bool)
}

// indexDef is one ordered view of a table: the table itself (name "") or a
// secondary index, and the attributes of its order key: the view's partition
// and sort key, then for a secondary index the table's keys, which make every
// entry unique.
type indexDef struct {
	name   string
	fields []string
}

// tableIndexes returns the table's views: the table first, then its global
// and local secondary indexes.
func tableIndexes(cfg *driver.TableConfig) []indexDef {
	defs := make([]indexDef, 0, 1+len(cfg.GSIs)+len(cfg.LSIs))
	defs = append(defs, indexDef{fields: []string{cfg.PartitionKey, cfg.SortKey}})

	for _, g := range cfg.GSIs {
		defs = append(defs, indexDef{name: g.Name, fields: []string{g.PartitionKey, g.SortKey, cfg.PartitionKey, cfg.SortKey}})
	}

	for _, l := range cfg.LSIs {
		defs = append(defs, indexDef{name: l.Name, fields: []string{cfg.PartitionKey, l.SortKey, cfg.SortKey}})
	}

	return defs
}

// indexNamed returns the view a Query or Scan names, "" for the table.
func indexNamed(cfg *driver.TableConfig, name string) indexDef {
	for _, d := range tableIndexes(cfg) {
		if d.name == name {
			return d
		}
	}

	return indexDef{name: name}
}

// entry returns item's entry in the view. A global index holds only the items
// that carry its partition key; the table and a local index hold every item.
func (d indexDef) entry(item map[string]any) (string, bool) {
	if item == nil || len(d.fields) == 0 {
		return "", false
	}

	if _, ok := item[d.fields[0]]; !ok {
		return "", false
	}

	return d.name + indexSep + orderKeyOf(item, d.fields...), true
}

// partition returns the prefix every entry of the view's partition pk starts
// with.
func (d indexDef) partition(pk any) string {
	return d.name + indexSep + string(appendOrderKey(nil, pk))
}

// setItem stores item under key and moves its order index entries.
func (td *tableData) setItem(key string, item map[string]any) {
	old, _ := td.items.Get(key)
	td.items.Set(key, item)
	td.reindex(key, old, item)
}

// deleteItem removes the item under key and its order index entries.
func (td *tableData) deleteItem(key string) {
	old, ok := td.items.Get(key)
	if !ok {
		return
	}

	td.items.Delete(key)
	td.reindex(key, old, nil)
}

// reindex replaces the entries of the item under key, given its old and new
// value (nil when absent), in every view of the table.
func (td *tableData) reindex(key string, old, cur map[string]any) {
	for _, d := range tableIndexes(&td.config) {
		was, had := d.entry(old)
		now, has := d.entry(cur)

		if had && (!has || was != now) {
			td.order.Delete(was)
		}

		if has && (!had || was != now) {
			td.order.Set(now, key)
		}
	}
}

// indexItems adds the entries of a new global index for the items the table
// already holds.
func (td *tableData) indexItems(d indexDef) {
	for key, item := range td.items.All() {
		if e, ok := d.entry(item); ok {
			td.order.Set(e, key)
		}
	}
}

// dropIndex removes every entry of a deleted index.
func (td *tableData) dropIndex(name string) {
	prefix := name + indexSep

	var gone []string

	td.order.RangeFrom(prefix, 0, func(entry, _ string) bool {
		if !strings.HasPrefix(entry, prefix) {
			return false
		}

		gone = append(gone, entry)

		return true
	})

	for _, e := range gone {
		td.order.Delete(e)
	}
}
