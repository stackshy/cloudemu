package firestore

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var testDoc = driver.FirestoreDocument{Collection: "cities", ID: "SF"}

func set(doc driver.FirestoreDocument, fields map[string]any) driver.FirestoreWrite {
	return driver.FirestoreWrite{FirestoreDocument: doc, Fields: fields}
}

func commitWrites(m *Mock, tx string, writes ...driver.FirestoreWrite) (*driver.FirestoreCommitResult, error) {
	return m.Commit(context.Background(), driver.FirestoreCommit{
		Project: "p", Database: driver.FirestoreDefaultDatabase, Transaction: tx, Writes: writes,
	})
}

func readDocs(t *testing.T, m *Mock, tx string, docs ...driver.FirestoreDocument) *driver.FirestoreReadResult {
	t.Helper()

	res, err := m.ReadDocuments(context.Background(), driver.FirestoreRead{
		Project: "p", Database: driver.FirestoreDefaultDatabase, Transaction: tx, Documents: docs,
	})
	require.NoError(t, err)

	return res
}

func begin(t *testing.T, m *Mock) string {
	t.Helper()

	tx, err := m.BeginTransaction(context.Background(), "p", driver.FirestoreDefaultDatabase)
	require.NoError(t, err)

	return tx
}

// TestCommitConflictingTransactionsOneWins commits many transactions that all
// read the document before any of them writes it.
func TestCommitConflictingTransactionsOneWins(t *testing.T) {
	m := newTestMock()

	_, err := commitWrites(m, "", set(testDoc, map[string]any{"n": int64(0)}))
	require.NoError(t, err)

	const racers = 16

	txs := make([]string, racers)
	for i := range txs {
		txs[i] = begin(t, m)
		readDocs(t, m, txs[i], testDoc)
	}

	var wg sync.WaitGroup

	errs := make([]error, racers)

	for i := range racers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, errs[i] = commitWrites(m, txs[i], set(testDoc, map[string]any{"n": int64(i + 1)}))
		}()
	}

	wg.Wait()

	won := -1

	for i, err := range errs {
		if err == nil {
			assert.Equal(t, -1, won, "a second transaction committed")

			won = i

			continue
		}

		assert.Equal(t, cerrors.Aborted, cerrors.GetCode(err))
		assert.Contains(t, err.Error(), "projects/p/databases/(default)/documents/cities/SF")
	}

	require.NotEqual(t, -1, won, "no transaction committed")
	assert.Equal(t, int64(won+1), readDocs(t, m, "", testDoc).Items[0]["n"])
}

// TestCommitExistsPreconditionOneWins creates one document from many callers.
func TestCommitExistsPreconditionOneWins(t *testing.T) {
	m := newTestMock()
	missing := false

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for range 16 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			w := set(testDoc, nil)
			w.Precondition = &driver.FirestorePrecondition{Exists: &missing}

			_, err := commitWrites(m, "", w)

			mu.Lock()
			defer mu.Unlock()

			if err == nil {
				created++
			} else {
				assert.True(t, cerrors.IsAlreadyExists(err), "%v", err)
			}
		}()
	}

	wg.Wait()
	assert.Equal(t, 1, created)
}

func TestCommitIsAllOrNothing(t *testing.T) {
	m := newTestMock()
	yes := true
	fresh := driver.FirestoreDocument{Collection: "fresh", ID: "a"}
	stale := time.Unix(1, 0)

	for name, tc := range map[string]struct {
		bad  driver.FirestoreWrite
		code cerrors.Code
	}{
		"missing document": {driver.FirestoreWrite{
			FirestoreDocument: testDoc, Precondition: &driver.FirestorePrecondition{Exists: &yes},
		}, cerrors.NotFound},
		"update time": {driver.FirestoreWrite{
			FirestoreDocument: testDoc, Precondition: &driver.FirestorePrecondition{UpdateTime: &stale},
		}, cerrors.FailedPrecondition},
		"reserved id":     {set(driver.FirestoreDocument{Collection: "c", ID: "__x__"}, nil), cerrors.InvalidArgument},
		"dot id":          {set(driver.FirestoreDocument{Collection: "..", ID: "x"}, nil), cerrors.InvalidArgument},
		"long id":         {set(driver.FirestoreDocument{Collection: "c", ID: strings.Repeat("x", 1501)}, nil), cerrors.InvalidArgument},
		"empty transform": {driver.FirestoreWrite{FirestoreDocument: testDoc, Kind: driver.FirestoreTransformOnly}, cerrors.InvalidArgument},
		"empty path":      {driver.FirestoreWrite{FirestoreDocument: testDoc, Mask: [][]string{{}}}, cerrors.InvalidArgument},
	} {
		_, err := commitWrites(m, "", set(fresh, map[string]any{"a": true}), tc.bad)
		assert.Equal(t, tc.code, cerrors.GetCode(err), "%s: %v", name, err)
	}

	tables, err := m.ListTables(context.Background())
	require.NoError(t, err)
	assert.Empty(t, tables, "a failed commit stored a document")
}

// TestCommitWritesSeeEarlierWrites writes one document several times in one
// commit: masks, transforms and a delete each build on the write before.
func TestCommitWritesSeeEarlierWrites(t *testing.T) {
	m := newTestMock()

	res, err := commitWrites(m, "",
		set(testDoc, map[string]any{"n": int64(1), "gone": true, "m": map[string]any{"a": int64(1), "b": int64(2)}}),
		driver.FirestoreWrite{
			FirestoreDocument: testDoc, Fields: map[string]any{"m": map[string]any{"a": int64(9)}},
			Mask: [][]string{{"m", "a"}, {"gone"}, {"absent", "x"}, {"m", "b"}},
		},
		driver.FirestoreWrite{FirestoreDocument: testDoc, Kind: driver.FirestoreTransformOnly, Transforms: []driver.FirestoreTransform{
			{Path: []string{"n"}, Op: driver.FirestoreIncrement, Operand: int64(4)},
			{Path: []string{"m", "at"}, Op: driver.FirestoreServerTime},
		}},
	)
	require.NoError(t, err)
	assert.Equal(t, []any{int64(5), res.CommitTime}, res.Results[2].TransformResults)

	item := readDocs(t, m, "", testDoc).Items[0]
	assert.Equal(t, map[string]any{
		"n": int64(5), "m": map[string]any{"a": int64(9), "at": res.CommitTime},
		firestorevalue.KeyID: "SF", firestorevalue.KeyCreateTime: res.CommitTime, firestorevalue.KeyUpdateTime: res.CommitTime,
	}, item)

	_, err = commitWrites(m, "",
		driver.FirestoreWrite{FirestoreDocument: testDoc, Kind: driver.FirestoreDelete},
		driver.FirestoreWrite{FirestoreDocument: driver.FirestoreDocument{Collection: "never", ID: "x"}, Kind: driver.FirestoreDelete},
	)
	require.NoError(t, err)
	assert.Nil(t, readDocs(t, m, "", testDoc).Items[0])
}

func TestCommitTransforms(t *testing.T) {
	for name, tc := range map[string]struct {
		cur    any
		tr     driver.FirestoreTransform
		want   any
		result any
	}{
		"increment absent":     {nil, driver.FirestoreTransform{Op: driver.FirestoreIncrement, Operand: int64(2)}, int64(2), int64(2)},
		"increment mixed":      {int64(1), driver.FirestoreTransform{Op: driver.FirestoreIncrement, Operand: 0.5}, 1.5, 1.5},
		"maximum operand":      {int64(1), driver.FirestoreTransform{Op: driver.FirestoreMaximum, Operand: 3.5}, 3.5, 3.5},
		"maximum tie":          {int64(3), driver.FirestoreTransform{Op: driver.FirestoreMaximum, Operand: 3.0}, int64(3), int64(3)},
		"maximum of text":      {"x", driver.FirestoreTransform{Op: driver.FirestoreMaximum, Operand: int64(1)}, int64(1), int64(1)},
		"minimum current":      {int64(1), driver.FirestoreTransform{Op: driver.FirestoreMinimum, Operand: math.Inf(1)}, int64(1), int64(1)},
		"append missing":       {[]any{"a"}, driver.FirestoreTransform{Op: driver.FirestoreAppendMissing, Elements: []any{"a", "b", "b"}}, []any{"a", "b"}, nil},
		"append to text":       {"x", driver.FirestoreTransform{Op: driver.FirestoreAppendMissing, Elements: []any{"b"}}, []any{"b"}, nil},
		"remove all":           {[]any{"a", "b", "a"}, driver.FirestoreTransform{Op: driver.FirestoreRemoveAll, Elements: []any{"a"}}, []any{"b"}, nil},
		"remove from an unset": {nil, driver.FirestoreTransform{Op: driver.FirestoreRemoveAll, Elements: []any{"a"}}, []any{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			tc.tr.Path = []string{"f"}

			_, err := commitWrites(m, "", set(testDoc, map[string]any{"f": tc.cur}))
			require.NoError(t, err)

			res, err := commitWrites(m, "", driver.FirestoreWrite{
				FirestoreDocument: testDoc, Kind: driver.FirestoreTransformOnly, Transforms: []driver.FirestoreTransform{tc.tr},
			})
			require.NoError(t, err)
			assert.Equal(t, []any{tc.result}, res.Results[0].TransformResults)

			item := readDocs(t, m, "", testDoc).Items[0]
			assert.Equal(t, tc.want, item["f"])
		})
	}
}

func TestBatchWriteFailsOneByOne(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	yes := true
	ok := driver.FirestoreDocument{Collection: "cities", ID: "ok"}

	res, err := m.BatchWrite(ctx, "p", driver.FirestoreDefaultDatabase, []driver.FirestoreWrite{
		{FirestoreDocument: testDoc, Precondition: &driver.FirestorePrecondition{Exists: &yes}}, set(ok, nil),
	})
	require.NoError(t, err)
	assert.True(t, cerrors.IsNotFound(res.Results[0].Err), "%v", res.Results[0].Err)
	require.NoError(t, res.Results[1].Err)

	items := readDocs(t, m, "", testDoc, ok).Items
	assert.Nil(t, items[0])
	assert.NotNil(t, items[1])

	_, err = m.BatchWrite(ctx, "p", driver.FirestoreDefaultDatabase, []driver.FirestoreWrite{set(ok, nil), set(ok, nil)})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
}

// TestCommitTimeAdvancesUnderFrozenClock also holds after a restore into a
// provider whose clock is behind the saved state.
func TestCommitTimeAdvancesUnderFrozenClock(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	var last time.Time

	for range 3 {
		res, err := commitWrites(m, "", set(testDoc, nil))
		require.NoError(t, err)
		assert.True(t, res.CommitTime.After(last), "%v after %v", res.CommitTime, last)

		last = res.CommitTime
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	behind := New(config.NewOptions(config.WithClock(config.NewFakeClock(last.Add(-time.Hour)))))
	require.NoError(t, behind.Restore(ctx, seg))
	assert.True(t, behind.ReadTime().Equal(last), "read time %v, want the last commit %v", behind.ReadTime(), last)

	res, err := commitWrites(behind, "", set(testDoc, nil))
	require.NoError(t, err)
	assert.True(t, res.CommitTime.After(last), "commit after the restore at %v, want later than %v", res.CommitTime, last)

	// Restoring the older state does not take the commit time back.
	require.NoError(t, behind.Restore(ctx, seg))
	assert.True(t, behind.ReadTime().Equal(res.CommitTime))
}

// TestTransactionReadTime reads inside a transaction: the read time is the
// clock's, and never before the update time of a document it returns.
func TestTransactionReadTime(t *testing.T) {
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk)))

	for range 2 {
		_, err := commitWrites(m, "", set(testDoc, nil))
		require.NoError(t, err)
	}

	tx := begin(t, m)
	res := readDocs(t, m, tx, testDoc)
	assert.Equal(t, updateTime(res.Items[0]), res.ReadTime)

	clk.Advance(time.Minute)
	assert.Equal(t, clk.Now(), readDocs(t, m, tx, testDoc).ReadTime)

	_, err := commitWrites(m, tx, set(testDoc, nil))
	assert.NoError(t, err)
}

func TestTransactionEnds(t *testing.T) {
	ctx := context.Background()
	clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))

	for name, end := range map[string]func(m *Mock, tx string) error{
		"commit":   func(m *Mock, tx string) error { _, err := commitWrites(m, tx); return err },
		"rollback": func(m *Mock, tx string) error { return m.RollbackTransaction(ctx, tx) },
		"expiry":   func(*Mock, string) error { clk.Advance(transactionTTL + time.Second); return nil },
		"restore": func(m *Mock, _ string) error {
			seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
			if err != nil {
				return err
			}

			return m.Restore(ctx, seg)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := New(config.NewOptions(config.WithClock(clk)))
			tx := begin(t, m)
			require.NoError(t, end(m, tx))

			_, err := commitWrites(m, tx, set(testDoc, nil))
			assert.True(t, cerrors.IsInvalidArgument(err), "commit: %v", err)

			_, err = m.ReadDocuments(ctx, driver.FirestoreRead{Project: "p", Database: driver.FirestoreDefaultDatabase, Transaction: tx})
			assert.True(t, cerrors.IsInvalidArgument(err), "read: %v", err)
			assert.Nil(t, readDocs(t, m, "", testDoc).Items[0])

			begin(t, m)
			assert.Len(t, m.transactions, 1, "an ended transaction is kept")
		})
	}

	// A token is good only for the database it was issued for.
	m := New(config.NewOptions(config.WithClock(clk)))
	_, err := m.CreateFirestoreDatabase(ctx, driver.FirestoreDatabase{Project: "p", DatabaseID: "other", LocationID: "nam5"})
	require.NoError(t, err)

	_, err = m.Commit(ctx, driver.FirestoreCommit{Project: "p", Database: "other", Transaction: begin(t, m)})
	assert.True(t, cerrors.IsInvalidArgument(err), "%v", err)
}

// TestCommitTTLAndListeners commits over a document whose TTL passed, in a
// collection with a listener.
func TestCommitTTLAndListeners(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	table := firestorevalue.CollectionKey("p", driver.FirestoreDefaultDatabase, testDoc.Collection)
	missing := false

	create := set(testDoc, map[string]any{"ttl": int64(1)})
	create.Precondition = &driver.FirestorePrecondition{Exists: &missing}

	_, err := commitWrites(m, "", create)
	require.NoError(t, err)
	require.NoError(t, m.UpdateTTL(ctx, table, driver.TTLConfig{Enabled: true, AttributeName: "ttl"}))
	require.NoError(t, m.UpdateStreamConfig(ctx, table, driver.StreamConfig{Enabled: true, ViewType: ViewNewAndOld}))

	create.Fields = nil
	_, err = commitWrites(m, "", create)
	require.NoError(t, err)

	_, err = commitWrites(m, "", driver.FirestoreWrite{FirestoreDocument: testDoc, Kind: driver.FirestoreDelete})
	require.NoError(t, err)

	recs, err := m.GetStreamRecords(ctx, table, 0, "")
	require.NoError(t, err)
	require.Len(t, recs.Records, 2)
	assert.Equal(t, "INSERT", recs.Records[0].EventType)
	assert.Equal(t, "REMOVE", recs.Records[1].EventType)
}

// TestCommitMetrics counts the documents of a commit and of a read, per
// collection. A failed commit counts nothing.
func TestCommitMetrics(t *testing.T) {
	mon := &firestoreMonMock{data: map[string][]mondriver.MetricDatum{}}
	m := newTestMock()
	m.SetMonitoring(mon)

	other := driver.FirestoreDocument{Collection: "cities", ID: "LA"}

	_, err := commitWrites(m, "", set(testDoc, nil), set(other, nil))
	require.NoError(t, err)

	_, err = commitWrites(m, "bogus", set(testDoc, nil))
	require.Error(t, err)

	readDocs(t, m, "", testDoc, other, driver.FirestoreDocument{Collection: "cities", ID: "missing"})

	_, err = commitWrites(m, "", driver.FirestoreWrite{FirestoreDocument: other, Kind: driver.FirestoreDelete})
	require.NoError(t, err)

	for metric, want := range map[string]float64{metricWrites: 2, metricReads: 2, metricDeletes: 1} {
		got := mon.data["firestore.googleapis.com/"+metric]
		if assert.Len(t, got, 1, metric) {
			assert.InDelta(t, want, got[0].Value, 0, metric)
		}
	}
}

// TestCommitTransformNumbers checks a transform on the value the update of the
// same write set, at the edges of Firestore's number rules.
func TestCommitTransformNumbers(t *testing.T) {
	const exact = int64(1) << 53

	inc := func(n int64) driver.FirestoreTransform {
		return driver.FirestoreTransform{Op: driver.FirestoreIncrement, Operand: n}
	}
	maximum := func(v any) driver.FirestoreTransform {
		return driver.FirestoreTransform{Op: driver.FirestoreMaximum, Operand: v}
	}
	minimum := func(v any) driver.FirestoreTransform {
		return driver.FirestoreTransform{Op: driver.FirestoreMinimum, Operand: v}
	}

	for name, tc := range map[string]struct {
		cur  any
		tr   driver.FirestoreTransform
		want any
	}{
		"increment saturates up":   {int64(math.MaxInt64), inc(1), int64(math.MaxInt64)},
		"increment saturates down": {int64(math.MinInt64), inc(-1), int64(math.MinInt64)},
		"maximum is exact":         {exact, maximum(exact + 1), exact + 1},
		"minimum is exact":         {exact + 1, minimum(exact), exact},
		"append equal number": {
			[]any{int64(3)}, driver.FirestoreTransform{Op: driver.FirestoreAppendMissing, Elements: []any{3.0}},
			[]any{int64(3)},
		},
		"remove equal number": {
			[]any{int64(3)}, driver.FirestoreTransform{Op: driver.FirestoreRemoveAll, Elements: []any{3.0}}, []any{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			tc.tr.Path = []string{"f"}
			w := set(testDoc, map[string]any{"f": tc.cur})
			w.Transforms = []driver.FirestoreTransform{tc.tr}

			_, err := commitWrites(m, "", w)
			require.NoError(t, err)
			assert.Equal(t, tc.want, readDocs(t, m, "", testDoc).Items[0]["f"])
		})
	}

	for name, tr := range map[string]driver.FirestoreTransform{
		"maximum of NaN": maximum(math.NaN()), "minimum of NaN": minimum(math.NaN()),
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			tr.Path = []string{"f"}
			w := set(testDoc, map[string]any{"f": int64(7)})
			w.Transforms = []driver.FirestoreTransform{tr}

			_, err := commitWrites(m, "", w)
			require.NoError(t, err)

			got, ok := readDocs(t, m, "", testDoc).Items[0]["f"].(float64)
			assert.True(t, ok && math.IsNaN(got), "got %v", got)
		})
	}
}
