package cosmosdb

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// newTTLMock returns a mock whose docTable has a default TTL in seconds, or
// none when ttl is nil, and the clock of the mock.
func newTTLMock(t *testing.T, ttl *int32) (*Mock, *config.FakeClock) {
	t.Helper()

	clk := config.NewFakeClock(time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clk)))

	require.NoError(t, m.CreateTable(context.Background(), driver.TableConfig{Name: docTable, PartitionKey: "pk", SortKey: "id"}))
	m.Meta().SetContainerSettings(docTable, driver.CosmosContainerSettings{DefaultTTL: ttl, UniqueKeys: [][]string{{"/email"}}})

	return m, clk
}

func seconds(n int32) *int32 { return &n }

// readers is every way to read the document with id 1.
func readers(m *Mock) map[string]func() (int, error) {
	ctx := context.Background()
	count := func(r *driver.QueryResult, err error) (int, error) {
		if err != nil {
			return 0, err
		}

		return len(r.Items), nil
	}

	return map[string]func() (int, error){
		"GetItem": func() (int, error) {
			_, err := m.GetItem(ctx, docTable, doc("1", ""))
			if cerrors.IsNotFound(err) {
				return 0, nil
			}

			return 1, err
		},
		"BatchGetItems": func() (int, error) {
			items, err := m.BatchGetItems(ctx, docTable, []map[string]any{doc("1", "")})
			return len(items), err
		},
		"Query": func() (int, error) {
			return count(m.Query(ctx, driver.QueryInput{Table: docTable, KeyCondition: driver.KeyCondition{PartitionKey: "pk", PartitionVal: "a"}}))
		},
		"Scan": func() (int, error) { return count(m.Scan(ctx, driver.ScanInput{Table: docTable})) },
	}
}

// TestTTLAfterRestore checks that every read path drops and deletes a document
// that expired after a restore.
func TestTTLAfterRestore(t *testing.T) {
	ctx := context.Background()

	for name := range readers(nil) {
		t.Run(name, func(t *testing.T) {
			src, _ := newTTLMock(t, seconds(4))
			_, _, err := src.WriteDocument(ctx, docTable, doc("1", "x"), driver.CosmosCreate, "")
			require.NoError(t, err)

			saved, err := snapshottest.Take(ctx, src, snapshot.Options{})
			require.NoError(t, err)

			m, clk := newTTLMock(t, nil)
			require.NoError(t, m.Restore(ctx, saved))

			read := readers(m)[name]

			clk.Advance(3 * time.Second)

			n, err := read()
			require.NoError(t, err)
			require.Equal(t, 1, n, "before the TTL")

			clk.Advance(3 * time.Second)

			n, err = read()
			require.NoError(t, err)
			assert.Zero(t, n, "after the TTL")
			assert.Zero(t, m.tables[docTable].items.Len(), "the read deletes the document")
		})
	}
}

// TestTTLPrecedence covers the container default against the document's ttl.
func TestTTLPrecedence(t *testing.T) {
	tests := []struct {
		name         string
		defaultTTL   *int32
		ttl          any
		wait         time.Duration
		wantNotFound bool
	}{
		{name: "off", ttl: float64(1), wait: time.Hour},
		{name: "on without a default", defaultTTL: seconds(-1), wait: time.Hour},
		{name: "own ttl, on without a default", defaultTTL: seconds(-1), ttl: float64(5), wait: 6 * time.Second, wantNotFound: true},
		{name: "default", defaultTTL: seconds(5), wait: 6 * time.Second, wantNotFound: true},
		{name: "at the default", defaultTTL: seconds(5), wait: 5 * time.Second},
		{name: "own longer", defaultTTL: seconds(5), ttl: float64(60), wait: 6 * time.Second},
		{name: "own shorter", defaultTTL: seconds(60), ttl: float64(5), wait: 6 * time.Second, wantNotFound: true},
		{name: "own never", defaultTTL: seconds(5), ttl: float64(-1), wait: time.Hour},
		{name: "not a number", defaultTTL: seconds(5), ttl: "60", wait: 6 * time.Second, wantNotFound: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			m, clk := newTTLMock(t, tt.defaultTTL)

			d := doc("1", "x")
			if tt.ttl != nil {
				d["ttl"] = tt.ttl
			}

			require.NoError(t, m.PutItem(ctx, docTable, d))
			clk.Advance(tt.wait)

			_, err := m.GetItem(ctx, docTable, doc("1", ""))
			assert.Equal(t, tt.wantNotFound, cerrors.IsNotFound(err), "%v", err)
		})
	}
}

// TestTTLChangeAppliesToStoredDocuments turns a default TTL on after the write.
func TestTTLChangeAppliesToStoredDocuments(t *testing.T) {
	ctx := context.Background()
	m, clk := newTTLMock(t, nil)
	require.NoError(t, m.PutItem(ctx, docTable, doc("1", "x")))

	clk.Advance(time.Minute)
	m.Meta().SetContainerSettings(docTable, driver.CosmosContainerSettings{DefaultTTL: seconds(30)})

	_, err := m.GetItem(ctx, docTable, doc("1", ""))
	assert.True(t, cerrors.IsNotFound(err), "%v", err)
}

// TestTTLWritesSeeNoExpiredDocument checks that an expired document neither
// answers a write nor holds its unique value, and that the change feed reports
// it as removed before the new one.
func TestTTLWritesSeeNoExpiredDocument(t *testing.T) {
	ctx := context.Background()
	m, clk := newTTLMock(t, seconds(4))
	require.NoError(t, m.UpdateStreamConfig(ctx, docTable, driver.StreamConfig{Enabled: true, ViewType: ViewKeysOnly}))
	require.NoError(t, m.PutItem(ctx, docTable, doc("1", "x")))

	clk.Advance(6 * time.Second)

	_, err := m.UpdateItem(ctx, driver.UpdateItemInput{
		Table: docTable, Key: doc("1", ""), Actions: []driver.UpdateAction{{Action: "SET", Field: "n", Value: 1}},
	})
	require.True(t, cerrors.IsNotFound(err), "update: %v", err)

	_, err = m.PatchDocument(ctx, docTable, doc("1", ""), setPatch("/n", "1"), "")
	require.True(t, cerrors.IsNotFound(err), "patch: %v", err)

	require.NoError(t, m.PutItem(ctx, docTable, doc("2", "x")), "the expired document still holds its unique value")

	_, created, err := m.WriteDocument(ctx, docTable, doc("1", "y"), driver.CosmosCreate, "")
	require.NoError(t, err)
	assert.True(t, created)

	feed, err := m.GetStreamRecords(ctx, docTable, 0, "")
	require.NoError(t, err)

	events := make([]string, 0, len(feed.Records))
	for _, r := range feed.Records {
		events = append(events, r.EventType)
	}

	assert.Equal(t, []string{"INSERT", "INSERT", "REMOVE", "INSERT"}, events)
}

// TestTTLReadsKeepRewrittenDocument reads an expired document while a write
// brings it back: the reads must never delete the new one.
func TestTTLReadsKeepRewrittenDocument(t *testing.T) {
	ctx := context.Background()
	m, clk := newTTLMock(t, seconds(4))

	for range 50 {
		require.NoError(t, m.PutItem(ctx, docTable, doc("1", "x")))
		clk.Advance(6 * time.Second)

		var wg sync.WaitGroup

		for name, read := range readers(m) {
			wg.Go(func() {
				_, err := read()
				assert.NoError(t, err, name)
			})
		}

		wg.Go(func() { assert.NoError(t, m.PutItem(ctx, docTable, doc("1", "x"))) })
		wg.Go(func() { assert.NoError(t, m.UpdateTTL(ctx, docTable, driver.TTLConfig{})) })
		wg.Wait()

		_, err := m.GetItem(ctx, docTable, doc("1", ""))
		require.NoError(t, err)
	}
}
