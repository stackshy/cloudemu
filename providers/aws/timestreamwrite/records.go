package timestreamwrite

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

// Limits from the Timestream quotas page
// (https://docs.aws.amazon.com/timestream/latest/developerguide/ts-limits.html)
// and the WriteRecords / Record / Dimension API reference.
const (
	maxRecordsPerRequest  = 100
	maxDimensionsPerRec   = 128
	maxDimensionNameBytes = 60
	maxMeasureNameBytes   = 256
	maxMeasureValueBytes  = 2048
	maxMultiMeasures      = 256
	maxTimeBytes          = 256
	futureIngestionPeriod = 15 * time.Minute
	minNameLen            = 3
	maxResourceNameLen    = 256
	hoursPerDay           = 24
)

// storeMemory and storeMagnetic name the store a record was ingested into.
const msgNotUTF8 = "Names must be UTF-8 encoded."

const (
	storeMemory   = "MEMORY"
	storeMagnetic = "MAGNETIC"
)

// StoredRecord is a record as kept for a table: normalized (merged common
// attributes, defaults applied, time converted to epoch nanoseconds) so a query
// engine can read it directly.
type StoredRecord struct {
	Dimensions       []driver.Dimension
	MeasureName      string
	MeasureValueType string
	MeasureValue     string
	MeasureValues    []driver.MeasureValue
	TimeNanos        int64
	Version          int64
	Store            string
}

// normRecord is a record after merging common attributes and validation.
type normRecord struct {
	StoredRecord
	rejectReason string
}

// WriteRecords ingests records into a table. Records that fail the documented
// limits, fall outside the ingestion window, or conflict on version are
// collected into a RejectedRecordsError while every other record of the request
// is still written. A malformed request is a ValidationException and writes
// nothing.
func (m *Mock) WriteRecords(_ context.Context, in *driver.WriteRecordsInput) (*driver.RecordsIngested, error) {
	if err := validateWriteTarget(in); err != nil {
		return nil, err
	}

	norm := make([]normRecord, len(in.Records))

	for i := range in.Records {
		n, err := normalizeRecord(in.CommonAttributes, &in.Records[i])
		if err != nil {
			return nil, err
		}

		norm[i] = n
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ingested, rejected, err := m.applyLocked(in.DatabaseName, in.TableName, norm)
	if err != nil {
		return nil, err
	}

	if len(rejected) > 0 {
		return nil, &driver.RejectedRecordsError{Records: rejected}
	}

	return ingested, nil
}

func validateWriteTarget(in *driver.WriteRecordsInput) error {
	if n := len(in.DatabaseName); n < minNameLen || n > maxResourceNameLen {
		return validation("DatabaseName must be between %d and %d characters", minNameLen, maxResourceNameLen)
	}

	if n := len(in.TableName); n < minNameLen || n > maxResourceNameLen {
		return validation("TableName must be between %d and %d characters", minNameLen, maxResourceNameLen)
	}

	if len(in.Records) < 1 || len(in.Records) > maxRecordsPerRequest {
		return validation("Records must contain between 1 and %d records", maxRecordsPerRequest)
	}

	return nil
}

// applyLocked writes the normalized records to the table. m.mu must be held.
func (m *Mock) applyLocked(
	db, table string, norm []normRecord,
) (*driver.RecordsIngested, []driver.RejectedRecord, error) {
	if _, ok := m.databases.Get(db); !ok {
		return nil, nil, notFound("database %q does not exist", db)
	}

	key := tableKey(db, table)

	tbl, ok := m.tables.Get(key)
	if !ok {
		return nil, nil, notFound("table %q does not exist in database %q", table, db)
	}

	out, rejected := m.writeNormalizedLocked(key, &tbl, norm)

	return out, rejected, nil
}

// writeNormalizedLocked applies norm to the table's record store. m.mu must be
// held and the table must exist.
func (m *Mock) writeNormalizedLocked(
	key string, tbl *driver.Table, norm []normRecord,
) (*driver.RecordsIngested, []driver.RejectedRecord) {
	win := m.ingestWindow(tbl)

	store := m.records[key]
	if store == nil {
		store = map[string]StoredRecord{}
		m.records[key] = store
	}

	out := &driver.RecordsIngested{}

	var rejected []driver.RejectedRecord

	for i := range norm {
		n := &norm[i]
		idx := int32(i)

		if n.rejectReason != "" {
			rejected = append(rejected, driver.RejectedRecord{RecordIndex: idx, Reason: n.rejectReason})

			continue
		}

		storeName, reason := win.classify(n.TimeNanos)
		if reason != "" {
			rejected = append(rejected, driver.RejectedRecord{RecordIndex: idx, Reason: reason})

			continue
		}

		n.Store = storeName

		if existing, rej := upsert(store, &n.StoredRecord); rej {
			v := existing
			rejected = append(rejected, driver.RejectedRecord{
				RecordIndex: idx, ExistingVersion: &v,
				Reason: "A record with the same dimensions, timestamp and measure name already exists with a different " +
					"measure value and a version equal to or higher than the version in this request.",
			})

			continue
		}

		out.Total++

		if storeName == storeMagnetic {
			out.MagneticStore++
		} else {
			out.MemoryStore++
		}
	}

	return out, rejected
}

// upsert applies the documented version rules: a higher version replaces the
// stored record (or just its version when the value is unchanged); an identical
// record is accepted; a different value with an equal or lower version is
// rejected, returning the existing version.
func upsert(store map[string]StoredRecord, n *StoredRecord) (existingVersion int64, rejected bool) {
	id := recordIdentity(n)

	cur, ok := store[id]
	if !ok {
		store[id] = *n

		return 0, false
	}

	if sameMeasure(&cur, n) {
		if n.Version > cur.Version {
			cur.Version = n.Version
			store[id] = cur
		}

		return 0, false
	}

	if n.Version > cur.Version {
		store[id] = *n

		return 0, false
	}

	return cur.Version, true
}

func sameMeasure(a, b *StoredRecord) bool {
	return a.MeasureValueType == b.MeasureValueType && a.MeasureValue == b.MeasureValue &&
		slices.Equal(a.MeasureValues, b.MeasureValues)
}

// recordIdentity is the key a duplicate is detected on: the dimension set, the
// measure name and the timestamp.
func recordIdentity(r *StoredRecord) string {
	var b strings.Builder

	for _, d := range r.Dimensions {
		fmt.Fprintf(&b, "%d:%s=%d:%s;", len(d.Name), d.Name, len(d.Value), d.Value)
	}

	fmt.Fprintf(&b, "|%s|%d", r.MeasureName, r.TimeNanos)

	return b.String()
}

// window is the ingestion window of a table at one instant.
type window struct {
	now             time.Time
	memoryStart     time.Time
	magneticStart   time.Time
	magneticEnabled bool
	memHours        int64
}

func (m *Mock) ingestWindow(t *driver.Table) window {
	memHours := int64(defaultMemoryStoreRetentionHours)
	magDays := int64(defaultMagneticStoreRetentionDays)

	if t.RetentionProperties != nil {
		memHours = t.RetentionProperties.MemoryStoreRetentionPeriodInHours
		magDays = t.RetentionProperties.MagneticStoreRetentionPeriodInDays
	}

	now := m.now()

	return window{
		now:             now,
		memoryStart:     now.Add(-time.Duration(memHours) * time.Hour),
		magneticStart:   now.Add(-time.Duration(magDays) * hoursPerDay * time.Hour),
		magneticEnabled: magneticWritesEnabled(t.MagneticStoreWriteProperties),
		memHours:        memHours,
	}
}

func magneticWritesEnabled(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}

	var p struct {
		EnableMagneticStoreWrites bool `json:"EnableMagneticStoreWrites"`
	}

	return json.Unmarshal(raw, &p) == nil && p.EnableMagneticStoreWrites
}

// classify decides which store takes a timestamp, or why it is refused. Data
// older than the memory store retention goes to the magnetic store only when
// magnetic store writes are enabled on the table.
func (w *window) classify(timeNanos int64) (store, reason string) {
	t := time.Unix(0, timeNanos).UTC()

	switch {
	case t.After(w.now.Add(futureIngestionPeriod)):
		return "", fmt.Sprintf("The record timestamp is outside the time range of the data ingestion window "+
			"(more than %d minutes in the future).", int(futureIngestionPeriod.Minutes()))
	case !t.Before(w.memoryStart):
		return storeMemory, ""
	case w.magneticEnabled && !t.Before(w.magneticStart):
		return storeMagnetic, ""
	default:
		return "", fmt.Sprintf("The record timestamp is outside the time range of the data ingestion window "+
			"(memory store retention is %d hours).", w.memHours)
	}
}

// normalizeRecord merges the common attributes into rec, applies defaults and
// validates it. A malformed record is a ValidationException; a record that
// breaks a documented limit comes back with rejectReason set.
func normalizeRecord(common, rec *driver.Record) (normRecord, error) {
	merged := mergeRecord(common, rec)

	dims, err := mergeDimensions(common, rec)
	if err != nil {
		return normRecord{}, err
	}

	n := normRecord{StoredRecord: StoredRecord{Dimensions: dims, MeasureName: merged.MeasureName}}

	if merged.MeasureName == "" {
		return normRecord{}, validation("MeasureName is required")
	}

	if err := normalizeMeasure(&n, &merged); err != nil {
		return normRecord{}, err
	}

	if err := normalizeTime(&n, &merged); err != nil {
		return normRecord{}, err
	}

	n.Version = 1

	if merged.Version != nil {
		if *merged.Version < 1 {
			return normRecord{}, validation("Version must be 1 or greater")
		}

		n.Version = *merged.Version
	}

	n.rejectReason = limitViolation(&n.StoredRecord)

	return n, nil
}

// mergeRecord overlays the record's own scalar members on the common
// attributes. Dimensions are merged separately.
func mergeRecord(common, rec *driver.Record) driver.Record {
	out := *rec

	if common == nil {
		return out
	}

	if out.MeasureName == "" {
		out.MeasureName = common.MeasureName
	}

	if out.MeasureValue == "" {
		out.MeasureValue = common.MeasureValue
	}

	if out.MeasureValueType == "" {
		out.MeasureValueType = common.MeasureValueType
	}

	if len(out.MeasureValues) == 0 {
		out.MeasureValues = common.MeasureValues
	}

	if out.Time == "" {
		out.Time = common.Time
	}

	if out.TimeUnit == "" {
		out.TimeUnit = common.TimeUnit
	}

	if out.Version == nil {
		out.Version = common.Version
	}

	return out
}

// mergeDimensions unions the common and record dimensions. They may not
// overlap: a record must carry dimensions with unique names.
func mergeDimensions(common, rec *driver.Record) ([]driver.Dimension, error) {
	var all []driver.Dimension

	if common != nil {
		all = append(all, common.Dimensions...)
	}

	all = append(all, rec.Dimensions...)

	seen := make(map[string]bool, len(all))
	out := make([]driver.Dimension, 0, len(all))

	for _, d := range all {
		if d.Name == "" {
			return nil, validation("a dimension Name is required")
		}

		if d.DimensionValueType != "" && d.DimensionValueType != driver.MeasureVarchar {
			return nil, validation("DimensionValueType %q is not valid; the only value is VARCHAR", d.DimensionValueType)
		}

		if seen[d.Name] {
			return nil, validation("dimension %q is specified more than once; dimensions may not overlap", d.Name)
		}

		seen[d.Name] = true

		out = append(out, driver.Dimension{Name: d.Name, Value: d.Value, DimensionValueType: driver.MeasureVarchar})
	}

	slices.SortFunc(out, func(a, b driver.Dimension) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

func normalizeMeasure(n *normRecord, merged *driver.Record) error {
	n.MeasureValueType = merged.MeasureValueType
	if n.MeasureValueType == "" {
		n.MeasureValueType = driver.MeasureDouble
	}

	if !validMeasureType(n.MeasureValueType, true) {
		return validation("MeasureValueType %q is not valid", n.MeasureValueType)
	}

	if n.MeasureValueType == driver.MeasureMulti {
		return normalizeMulti(n, merged)
	}

	if len(merged.MeasureValues) > 0 {
		return validation("MeasureValues is only allowed for MeasureValueType MULTI")
	}

	if merged.MeasureValue == "" {
		return validation("MeasureValue is required")
	}

	if err := checkScalar(n.MeasureValueType, merged.MeasureValue); err != nil {
		return err
	}

	n.MeasureValue = merged.MeasureValue

	return nil
}

func normalizeMulti(n *normRecord, merged *driver.Record) error {
	if merged.MeasureValue != "" {
		return validation("MeasureValue is not allowed for MeasureValueType MULTI; use MeasureValues")
	}

	if len(merged.MeasureValues) == 0 {
		return validation("MeasureValues is required for MeasureValueType MULTI")
	}

	vals := make([]driver.MeasureValue, 0, len(merged.MeasureValues))

	for _, mv := range merged.MeasureValues {
		if mv.Name == "" {
			return validation("a MeasureValues entry requires a Name")
		}

		if !validMeasureType(mv.Type, false) {
			return validation("MeasureValues entry %q has invalid Type %q", mv.Name, mv.Type)
		}

		if mv.Value == "" {
			return validation("MeasureValues entry %q requires a Value", mv.Name)
		}

		if err := checkScalar(mv.Type, mv.Value); err != nil {
			return err
		}

		vals = append(vals, mv)
	}

	slices.SortFunc(vals, func(a, b driver.MeasureValue) int { return strings.Compare(a.Name, b.Name) })

	n.MeasureValues = vals

	return nil
}

func validMeasureType(t string, allowMulti bool) bool {
	switch t {
	case driver.MeasureDouble, driver.MeasureBigint, driver.MeasureVarchar, driver.MeasureBoolean, driver.MeasureTimestamp:
		return true
	case driver.MeasureMulti:
		return allowMulti
	}

	return false
}

// checkScalar verifies a measure value parses as its declared type.
func checkScalar(typ, v string) error {
	ok := true

	switch typ {
	case driver.MeasureDouble:
		f, err := strconv.ParseFloat(v, 64)
		ok = err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case driver.MeasureBigint, driver.MeasureTimestamp:
		_, err := strconv.ParseInt(v, 10, 64)
		ok = err == nil
	case driver.MeasureBoolean:
		ok = strings.EqualFold(v, "true") || strings.EqualFold(v, "false")
	}

	if !ok {
		return validation("measure value %q is not a valid %s", v, typ)
	}

	return nil
}

func normalizeTime(n *normRecord, merged *driver.Record) error {
	if merged.Time == "" {
		return validation("Time is required")
	}

	if len(merged.Time) > maxTimeBytes {
		return validation("Time must be at most %d characters", maxTimeBytes)
	}

	v, err := strconv.ParseInt(merged.Time, 10, 64)
	if err != nil {
		return validation("Time %q is not a valid epoch value", merged.Time)
	}

	unit := merged.TimeUnit
	if unit == "" {
		unit = driver.TimeUnitMilliseconds
	}

	mult, ok := unitNanos(unit)
	if !ok {
		return validation("TimeUnit %q is not valid", unit)
	}

	// An epoch value too large to hold in nanoseconds is far outside any
	// ingestion window; saturate so it is rejected rather than wrapping.
	if v > math.MaxInt64/mult || v < math.MinInt64/mult {
		n.TimeNanos = math.MaxInt64
		if v < 0 {
			n.TimeNanos = math.MinInt64
		}

		return nil
	}

	n.TimeNanos = v * mult

	return nil
}

func unitNanos(unit string) (int64, bool) {
	switch unit {
	case driver.TimeUnitSeconds:
		return int64(time.Second), true
	case driver.TimeUnitMilliseconds:
		return int64(time.Millisecond), true
	case driver.TimeUnitMicroseconds:
		return int64(time.Microsecond), true
	case driver.TimeUnitNanoseconds:
		return 1, true
	}

	return 0, false
}

// limitViolation returns a rejection reason when a record breaks a documented
// Timestream limit or naming constraint, or "" when it is within limits.
func limitViolation(r *StoredRecord) string {
	if len(r.Dimensions) > maxDimensionsPerRec {
		return fmt.Sprintf("A record may have at most %d dimensions.", maxDimensionsPerRec)
	}

	if len(r.MeasureName) > maxMeasureNameBytes {
		return fmt.Sprintf("The measure name exceeds the %d byte limit.", maxMeasureNameBytes)
	}

	if bad := badMeasureName(r.MeasureName); bad != "" {
		return bad
	}

	columns := map[string]bool{}

	for _, d := range r.Dimensions {
		if reason := badDimensionName(d.Name); reason != "" {
			return reason
		}

		columns[d.Name] = true
	}

	return measureLimitViolation(r, columns)
}

func measureLimitViolation(r *StoredRecord, columns map[string]bool) string {
	if r.MeasureValueType != driver.MeasureMulti {
		if len(r.MeasureValue) > maxMeasureValueBytes {
			return fmt.Sprintf("The measure value exceeds the %d byte limit.", maxMeasureValueBytes)
		}

		return ""
	}

	if len(r.MeasureValues) > maxMultiMeasures {
		return fmt.Sprintf("A multi-measure record may have at most %d measures.", maxMultiMeasures)
	}

	for _, mv := range r.MeasureValues {
		if bad := badMeasureName(mv.Name); bad != "" {
			return bad
		}

		if columns[mv.Name] {
			return fmt.Sprintf("The name %q is used more than once as a column name.", mv.Name)
		}

		columns[mv.Name] = true

		if len(mv.Value) > maxMeasureValueBytes {
			return fmt.Sprintf("The measure value exceeds the %d byte limit.", maxMeasureValueBytes)
		}
	}

	return ""
}

func reservedName(name string) bool {
	switch name {
	case "measure_value", "ts_non_existent_col", "time":
		return true
	}

	return strings.HasPrefix(name, "ts_") || strings.HasPrefix(name, "measure_name") ||
		strings.HasPrefix(name, "measure_value")
}

func badMeasureName(name string) string {
	if !utf8.ValidString(name) {
		return msgNotUTF8
	}

	if reservedName(name) || strings.Contains(name, ":") {
		return fmt.Sprintf("The measure name %q is reserved or contains a colon.", name)
	}

	return ""
}

func badDimensionName(name string) string {
	if len(name) > maxDimensionNameBytes {
		return fmt.Sprintf("The dimension name %q exceeds the %d byte limit.", name, maxDimensionNameBytes)
	}

	if !utf8.ValidString(name) {
		return msgNotUTF8
	}

	if reservedName(name) || strings.ContainsAny(name, ":\"  ") {
		return fmt.Sprintf("The dimension name %q is reserved or contains a forbidden character.", name)
	}

	for _, r := range name {
		if r < ' ' {
			return fmt.Sprintf("The dimension name %q contains a control character.", name)
		}
	}

	return ""
}
