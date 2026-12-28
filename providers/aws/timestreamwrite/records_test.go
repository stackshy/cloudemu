package timestreamwrite_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/timestreamwrite"
	"github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
)

var testBase = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func newClockMock() (*timestreamwrite.Mock, *config.FakeClock) {
	fc := config.NewFakeClock(testBase)

	return timestreamwrite.New(config.NewOptions(config.WithClock(fc))), fc
}

func setupTable(t *testing.T, m *timestreamwrite.Mock, retention *driver.RetentionProperties, magnetic bool) {
	t.Helper()

	createDatabase(t, m, "tsdb")

	in := &driver.CreateTableInput{DatabaseName: "tsdb", TableName: "tbl", RetentionProperties: retention}
	if magnetic {
		in.MagneticStoreWriteProperties = json.RawMessage(`{"EnableMagneticStoreWrites":true}`)
	}

	_, err := m.CreateTable(context.Background(), in)
	requireNoError(t, err)
}

func ms(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }

func scalar(name, val string, at time.Time) driver.Record {
	return driver.Record{
		Dimensions:  []driver.Dimension{{Name: "host", Value: "h1"}},
		MeasureName: name, MeasureValue: val, MeasureValueType: driver.MeasureDouble, Time: ms(at),
	}
}

func write(m *timestreamwrite.Mock, common *driver.Record, recs ...driver.Record) (*driver.RecordsIngested, error) {
	return m.WriteRecords(context.Background(), &driver.WriteRecordsInput{
		DatabaseName: "tsdb", TableName: "tbl", CommonAttributes: common, Records: recs,
	})
}

func rejections(t *testing.T, err error) []driver.RejectedRecord {
	t.Helper()

	recs, ok := cerrors.DetailOf[[]driver.RejectedRecord](err)
	if !ok {
		t.Fatalf("expected the rejected records as details, got %T: %v", err, err)
	}

	return recs
}

// stored returns the records kept for db/tbl, read back through a snapshot.
func stored(t *testing.T, m *timestreamwrite.Mock) []timestreamwrite.StoredRecord {
	t.Helper()

	raw, err := snapshottest.Take(context.Background(), m, snapshot.Options{})
	requireNoError(t, err)

	var snap struct {
		Records map[string]map[string]timestreamwrite.StoredRecord `json:"records"`
	}

	requireNoError(t, json.Unmarshal(raw.State, &snap))

	var out []timestreamwrite.StoredRecord
	for _, r := range snap.Records["tsdb/tbl"] {
		out = append(out, r)
	}

	return out
}

func TestWriteRecordsMergesCommonAttributes(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	common := &driver.Record{
		Dimensions:  []driver.Dimension{{Name: "region", Value: "eu"}},
		MeasureName: "cpu", MeasureValueType: driver.MeasureDouble, Time: ms(testBase), Version: ptr(int64(4)),
	}

	got, err := write(m, common,
		driver.Record{Dimensions: []driver.Dimension{{Name: "host", Value: "a"}}, MeasureValue: "0.5"},
		driver.Record{Dimensions: []driver.Dimension{{Name: "host", Value: "b"}}, MeasureValue: "0.7"},
	)
	requireNoError(t, err)
	assertEqual(t, got.Total, int32(2))
	assertEqual(t, got.MemoryStore, int32(2))
	assertEqual(t, got.MagneticStore, int32(0))

	recs := stored(t, m)
	assertEqual(t, len(recs), 2)

	for _, r := range recs {
		assertEqual(t, r.MeasureName, "cpu")
		assertEqual(t, r.Version, int64(4))
		assertEqual(t, len(r.Dimensions), 2)
		assertEqual(t, r.TimeNanos, testBase.UnixMilli()*int64(time.Millisecond))
	}
}

func assertRejected(t *testing.T, err error) {
	t.Helper()

	if len(rejections(t, err)) == 0 {
		t.Fatal("expected at least one rejected record")
	}
}

func ptr[T any](v T) *T { return &v }

func TestWriteRecordsMultiMeasureAndTimeUnits(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	rec := driver.Record{
		Dimensions:  []driver.Dimension{{Name: "host", Value: "a"}},
		MeasureName: "metrics", MeasureValueType: driver.MeasureMulti,
		MeasureValues: []driver.MeasureValue{
			{Name: "cpu", Type: driver.MeasureDouble, Value: "12.5"},
			{Name: "up", Type: driver.MeasureBoolean, Value: "true"},
			{Name: "procs", Type: driver.MeasureBigint, Value: "42"},
		},
		Time: strconv.FormatInt(testBase.Unix(), 10), TimeUnit: driver.TimeUnitSeconds,
	}

	got, err := write(m, nil, rec)
	requireNoError(t, err)
	assertEqual(t, got.Total, int32(1))

	recs := stored(t, m)
	assertEqual(t, len(recs), 1)
	assertEqual(t, len(recs[0].MeasureValues), 3)
	assertEqual(t, recs[0].TimeNanos, testBase.UnixNano())

	for unit, v := range map[string]int64{
		driver.TimeUnitMilliseconds: testBase.UnixMilli(),
		driver.TimeUnitMicroseconds: testBase.UnixMicro(),
		driver.TimeUnitNanoseconds:  testBase.UnixNano(),
	} {
		r := scalar("m_"+unit, "1", testBase)
		r.Time, r.TimeUnit = strconv.FormatInt(v, 10), unit

		_, err := write(m, nil, r)
		requireNoError(t, err)
	}

	assertEqual(t, len(stored(t, m)), 4)
}

func TestWriteRecordsValidation(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	base := scalar("cpu", "1", testBase)

	cases := map[string]func(r *driver.Record){
		"no measure name":      func(r *driver.Record) { r.MeasureName = "" },
		"no measure value":     func(r *driver.Record) { r.MeasureValue = "" },
		"bad double":           func(r *driver.Record) { r.MeasureValue = "abc" },
		"bad bigint":           func(r *driver.Record) { r.MeasureValueType, r.MeasureValue = driver.MeasureBigint, "1.5" },
		"bad boolean":          func(r *driver.Record) { r.MeasureValueType, r.MeasureValue = driver.MeasureBoolean, "yes" },
		"bad type":             func(r *driver.Record) { r.MeasureValueType = "STRING" },
		"multi without values": func(r *driver.Record) { r.MeasureValueType, r.MeasureValue = driver.MeasureMulti, "" },
		"scalar with values": func(r *driver.Record) {
			r.MeasureValues = []driver.MeasureValue{{Name: "a", Type: driver.MeasureDouble, Value: "1"}}
		},
		"no time":       func(r *driver.Record) { r.Time = "" },
		"bad time":      func(r *driver.Record) { r.Time = "yesterday" },
		"bad time unit": func(r *driver.Record) { r.TimeUnit = "DAYS" },
		"version zero":  func(r *driver.Record) { r.Version = ptr(int64(0)) },
		"dup dimension": func(r *driver.Record) {
			r.Dimensions = append(r.Dimensions, driver.Dimension{Name: "host", Value: "x"})
		},
	}

	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			r := base
			mut(&r)

			_, err := write(m, nil, r)
			requireError(t, err)
			assertException(t, err, driver.ExValidation)
		})
	}

	t.Run("common dimension overlaps record", func(t *testing.T) {
		_, err := write(m, &driver.Record{Dimensions: []driver.Dimension{{Name: "host", Value: "z"}}}, base)
		assertException(t, err, driver.ExValidation)
	})

	t.Run("no records", func(t *testing.T) {
		_, err := write(m, nil)
		assertException(t, err, driver.ExValidation)
	})

	t.Run("too many records", func(t *testing.T) {
		recs := make([]driver.Record, 101)
		for i := range recs {
			recs[i] = base
		}

		_, err := write(m, nil, recs...)
		assertException(t, err, driver.ExValidation)
	})

	assertEqual(t, len(stored(t, m)), 0)
}

func TestWriteRecordsMissingTargets(t *testing.T) {
	m, _ := newClockMock()

	_, err := write(m, nil, scalar("cpu", "1", testBase))
	assertException(t, err, driver.ExResourceNotFound)

	createDatabase(t, m, "tsdb")

	_, err = write(m, nil, scalar("cpu", "1", testBase))
	assertException(t, err, driver.ExResourceNotFound)

	_, err = m.WriteRecords(context.Background(), &driver.WriteRecordsInput{
		DatabaseName: "ab", TableName: "tbl", Records: []driver.Record{scalar("cpu", "1", testBase)},
	})
	assertException(t, err, driver.ExValidation)
}

func TestWriteRecordsRetentionWindow(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, &driver.RetentionProperties{MemoryStoreRetentionPeriodInHours: 2, MagneticStoreRetentionPeriodInDays: 30}, false)

	_, err := write(m, nil,
		scalar("ok_now", "1", testBase),
		scalar("ok_edge", "1", testBase.Add(-2*time.Hour+time.Minute)),
		scalar("too_old", "1", testBase.Add(-2*time.Hour-time.Minute)),
		scalar("future_ok", "1", testBase.Add(14*time.Minute)),
		scalar("too_future", "1", testBase.Add(16*time.Minute)),
	)
	requireError(t, err)
	assertRejected(t, err)

	rej := rejections(t, err)
	assertEqual(t, len(rej), 2)
	assertEqual(t, rej[0].RecordIndex, int32(2))
	assertEqual(t, rej[1].RecordIndex, int32(4))

	if rej[0].Reason == "" || rej[1].Reason == "" {
		t.Fatalf("rejected records need a reason")
	}

	// The valid records of the request were still written.
	assertEqual(t, len(stored(t, m)), 3)
}

func TestWriteRecordsMagneticStoreWrites(t *testing.T) {
	ret := &driver.RetentionProperties{MemoryStoreRetentionPeriodInHours: 1, MagneticStoreRetentionPeriodInDays: 2}

	t.Run("enabled", func(t *testing.T) {
		m, _ := newClockMock()
		setupTable(t, m, ret, true)

		got, err := write(m, nil,
			scalar("mem", "1", testBase),
			scalar("mag", "1", testBase.Add(-5*time.Hour)),
		)
		requireNoError(t, err)
		assertEqual(t, got.MemoryStore, int32(1))
		assertEqual(t, got.MagneticStore, int32(1))
		assertEqual(t, got.Total, int32(2))

		// Beyond magnetic retention is still refused.
		_, err = write(m, nil, scalar("ancient", "1", testBase.Add(-72*time.Hour)))
		assertRejected(t, err)
	})

	t.Run("disabled", func(t *testing.T) {
		m, _ := newClockMock()
		setupTable(t, m, ret, false)

		_, err := write(m, nil, scalar("mag", "1", testBase.Add(-5*time.Hour)))
		assertRejected(t, err)
	})
}

func TestWriteRecordsVersionUpsert(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	first := scalar("cpu", "1", testBase)
	_, err := write(m, nil, first)
	requireNoError(t, err)

	// Same value, same default version: identical duplicate is accepted.
	got, err := write(m, nil, first)
	requireNoError(t, err)
	assertEqual(t, got.Total, int32(1))

	// Different value, no version (defaults to 1): rejected with ExistingVersion.
	changed := scalar("cpu", "2", testBase)
	_, err = write(m, nil, changed)
	rej := rejections(t, err)
	assertEqual(t, len(rej), 1)

	if rej[0].ExistingVersion == nil || *rej[0].ExistingVersion != 1 {
		t.Fatalf("ExistingVersion = %v, want 1", rej[0].ExistingVersion)
	}

	// Version 2 upserts.
	changed.Version = ptr(int64(2))
	_, err = write(m, nil, changed)
	requireNoError(t, err)

	recs := stored(t, m)
	assertEqual(t, len(recs), 1)
	assertEqual(t, recs[0].MeasureValue, "2")
	assertEqual(t, recs[0].Version, int64(2))

	// Same value with a higher version only bumps the version.
	same := changed
	same.Version = ptr(int64(3))
	_, err = write(m, nil, same)
	requireNoError(t, err)
	assertEqual(t, stored(t, m)[0].Version, int64(3))

	// A lower version with a new value is rejected and reports version 3.
	stale := scalar("cpu", "9", testBase)
	stale.Version = ptr(int64(2))
	_, err = write(m, nil, stale)
	rej = rejections(t, err)

	if *rej[0].ExistingVersion != 3 {
		t.Fatalf("ExistingVersion = %d, want 3", *rej[0].ExistingVersion)
	}
}

func TestWriteRecordsLimitsRejectRecord(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	long := make([]byte, 61)
	for i := range long {
		long[i] = 'a'
	}

	bad := map[string]driver.Record{}

	r := scalar("cpu", "1", testBase)
	r.Dimensions = []driver.Dimension{{Name: "ts_host", Value: "x"}}
	bad["reserved dimension prefix"] = r

	r = scalar("cpu", "1", testBase)
	r.Dimensions = []driver.Dimension{{Name: string(long), Value: "x"}}
	bad["dimension name too long"] = r

	r = scalar("measure_value_x", "1", testBase)
	bad["reserved measure prefix"] = r

	r = scalar("time", "1", testBase)
	bad["system identifier"] = r

	r = scalar("a:b", "1", testBase)
	bad["colon in measure name"] = r

	for name, rec := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := write(m, nil, rec)
			assertRejected(t, err)
		})
	}
}

func TestWriteRecordsRejectedErrorShape(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	_, err := write(m, nil, scalar("time", "1", testBase))
	requireError(t, err)

	if got := cerrors.ReasonOf(err); got != driver.ExRejectedRecords {
		t.Fatalf("reason = %q, want %q", got, driver.ExRejectedRecords)
	}
}

func TestDeleteTableDropsRecords(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	_, err := write(m, nil, scalar("cpu", "1", testBase))
	requireNoError(t, err)
	requireNoError(t, m.DeleteTable(context.Background(), "tsdb", "tbl"))
	assertEqual(t, len(stored(t, m)), 0)

	_, err = write(m, nil, scalar("cpu", "1", testBase))
	assertException(t, err, driver.ExResourceNotFound)
}

func TestSnapshotRestoreKeepsRecords(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	_, err := write(m, nil, scalar("cpu", "1", testBase))
	requireNoError(t, err)

	raw, err := snapshottest.Take(context.Background(), m, snapshot.Options{})
	requireNoError(t, err)

	m2, _ := newClockMock()
	requireNoError(t, m2.Restore(context.Background(), raw))
	assertEqual(t, len(stored(t, m2)), 1)

	// Restored state keeps deduplicating on version.
	_, err = m2.WriteRecords(context.Background(), &driver.WriteRecordsInput{
		DatabaseName: "tsdb", TableName: "tbl", Records: []driver.Record{scalar("cpu", "5", testBase)},
	})
	assertRejected(t, err)
}

func TestWriteRecordsConcurrentWithDeleteTable(t *testing.T) {
	m, _ := newClockMock()
	setupTable(t, m, nil, false)

	var wg sync.WaitGroup

	for i := range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for j := range 50 {
				r := scalar("cpu"+strconv.Itoa(i), "1", testBase.Add(time.Duration(j)*time.Millisecond))
				_, err := write(m, nil, r)

				var apiErr *cerrors.Error
				if err != nil && !errors.As(err, &apiErr) {
					t.Errorf("unexpected error: %v", err)
				}
			}
		}()
	}

	wg.Add(1)

	go func() {
		defer wg.Done()

		_ = m.DeleteTable(context.Background(), "tsdb", "tbl")
	}()

	wg.Wait()

	// After the delete, no records survive and writes are NotFound.
	_, err := write(m, nil, scalar("cpu", "1", testBase))
	assertException(t, err, driver.ExResourceNotFound)
	assertEqual(t, len(stored(t, m)), 0)
}
