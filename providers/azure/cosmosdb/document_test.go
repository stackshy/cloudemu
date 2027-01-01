package cosmosdb

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const docTable = "acct/db/docs"

func newDocMock(t *testing.T, tables ...string) *Mock {
	t.Helper()

	m := newTestMock()

	for _, table := range append(tables, docTable) {
		require.NoError(t, m.CreateTable(context.Background(), driver.TableConfig{Name: table, PartitionKey: "pk", SortKey: "id"}))
	}

	m.Meta().SetContainerSettings(docTable, driver.CosmosContainerSettings{UniqueKeys: [][]string{{"/email"}}})

	return m
}

func doc(id, email string) map[string]any {
	return map[string]any{"pk": "a", "id": id, "email": email}
}

func setPatch(path, value string) *driver.CosmosPatch {
	return &driver.CosmosPatch{Operations: []driver.CosmosPatchOperation{{Op: "set", Path: path, Value: json.RawMessage(value)}}}
}

// TestWriteDocumentModes covers the existence rules of the three write modes.
func TestWriteDocumentModes(t *testing.T) {
	ctx := context.Background()
	m := newDocMock(t)

	_, _, err := m.WriteDocument(ctx, docTable, doc("1", "x"), driver.CosmosReplace, "")
	require.True(t, cerrors.IsNotFound(err), "replace of a missing document: %v", err)

	first, created, err := m.WriteDocument(ctx, docTable, doc("1", "x"), driver.CosmosCreate, "")
	require.NoError(t, err)
	assert.True(t, created)
	assert.NotEmpty(t, first["_etag"])
	assert.Equal(t, m.opts.Clock.Now().Unix(), first["_ts"])

	_, _, err = m.WriteDocument(ctx, docTable, doc("1", "x"), driver.CosmosCreate, "")
	require.True(t, cerrors.IsAlreadyExists(err), "second create: %v", err)

	second, created, err := m.WriteDocument(ctx, docTable, doc("1", "y"), driver.CosmosUpsert, "")
	require.NoError(t, err)
	assert.False(t, created)
	assert.NotEqual(t, first["_etag"], second["_etag"])

	_, _, err = m.WriteDocument(ctx, "acct/db/none", doc("1", "x"), driver.CosmosUpsert, "")
	require.True(t, cerrors.IsNotFound(err), "missing container: %v", err)
}

// TestDocumentIfMatch checks that replace, upsert, patch and delete refuse an _etag
// that is not the current one and leave the document alone.
func TestDocumentIfMatch(t *testing.T) {
	ctx := context.Background()
	m := newDocMock(t)

	old, _, err := m.WriteDocument(ctx, docTable, doc("1", "x"), driver.CosmosCreate, "")
	require.NoError(t, err)

	stale := old["_etag"].(string)

	cur, _, err := m.WriteDocument(ctx, docTable, doc("1", "y"), driver.CosmosReplace, stale)
	require.NoError(t, err)

	_, _, replaceErr := m.WriteDocument(ctx, docTable, doc("1", "z"), driver.CosmosReplace, stale)
	_, _, upsertErr := m.WriteDocument(ctx, docTable, doc("1", "z"), driver.CosmosUpsert, stale)
	_, patchErr := m.PatchDocument(ctx, docTable, doc("1", ""), setPatch("/email", `"z"`), stale)
	_, deleteErr := m.DeleteDocument(ctx, docTable, doc("1", ""), stale)

	for name, err := range map[string]error{
		"replace": replaceErr, "upsert": upsertErr, "patch": patchErr, "delete": deleteErr,
	} {
		assert.True(t, cerrors.GetCode(err) == cerrors.Aborted, "%s: %v", name, err)
		assert.Equal(t, driver.CosmosPreconditionFailed, cerrors.ReasonOf(err), name)
	}

	got, err := m.GetItem(ctx, docTable, doc("1", ""))
	require.NoError(t, err)
	assert.Equal(t, cur, got)

	deleted, err := m.DeleteDocument(ctx, docTable, doc("1", ""), cur["_etag"].(string))
	require.NoError(t, err)
	assert.Equal(t, cur, deleted)
}

// TestEtagAfterRestore checks that no write after a restore gets an _etag that
// was handed out before it, so a stale If-Match never matches by accident.
func TestEtagAfterRestore(t *testing.T) {
	ctx := context.Background()
	m := newDocMock(t)
	seen := map[any]bool{}

	write := func(m *Mock, email string) {
		t.Helper()

		stored, _, err := m.WriteDocument(ctx, docTable, doc("1", email), driver.CosmosUpsert, "")
		require.NoError(t, err)
		require.False(t, seen[stored["_etag"]], "_etag %v was already used", stored["_etag"])

		seen[stored["_etag"]] = true
	}

	write(m, "a")

	saved, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	for i := range 5 {
		write(m, fmt.Sprint(i))
	}

	require.NoError(t, m.Restore(ctx, saved))

	other := newTestMock()
	require.NoError(t, other.Restore(ctx, saved))

	for i := range 6 {
		write(m, fmt.Sprint(i))
		write(other, fmt.Sprint(i))
	}
}

// TestUniqueKeyOneWinner runs concurrent creates, puts and patches that all
// want the same unique value: exactly one gets it.
func TestUniqueKeyOneWinner(t *testing.T) {
	ctx := context.Background()
	m := newDocMock(t)

	const each = 8

	for i := range each {
		require.NoError(t, m.PutItem(ctx, docTable, doc(fmt.Sprintf("p%d", i), fmt.Sprintf("own%d", i))))
	}

	var (
		wg   sync.WaitGroup
		wins atomic.Int32
	)

	try := func(write func() error) {
		wg.Go(func() {
			err := write()
			if err == nil {
				wins.Add(1)
				return
			}

			assert.True(t, cerrors.IsAlreadyExists(err), "%v", err)
		})
	}

	for i := range each {
		try(func() error {
			_, _, err := m.WriteDocument(ctx, docTable, doc(fmt.Sprintf("c%d", i), "same"), driver.CosmosCreate, "")
			return err
		})
		try(func() error { return m.PutItem(ctx, docTable, doc(fmt.Sprintf("i%d", i), "same")) })
		try(func() error {
			_, err := m.PatchDocument(ctx, docTable, doc(fmt.Sprintf("p%d", i), ""), setPatch("/email", `"same"`), "")
			return err
		})
	}

	wg.Wait()
	assert.EqualValues(t, 1, wins.Load())
}

// TestBatchIsAtomic checks that a batch that breaks a unique key stores nothing.
func TestBatchIsAtomic(t *testing.T) {
	ctx := context.Background()
	m := newDocMock(t)

	err := m.BatchPutItems(ctx, docTable, []map[string]any{doc("1", "same"), doc("2", "same")})
	require.True(t, cerrors.IsAlreadyExists(err), "%v", err)

	_, err = m.GetItem(ctx, docTable, doc("1", ""))
	require.True(t, cerrors.IsNotFound(err), "%v", err)

	// The batch frees a value and takes it again.
	require.NoError(t, m.PutItem(ctx, docTable, doc("1", "same")))
	require.NoError(t, m.TransactWriteItems(ctx, docTable, []map[string]any{doc("2", "same")}, []map[string]any{doc("1", "")}))
}

// TestContainersDoNotBlock writes to one container while a write of another
// one holds its lock.
func TestContainersDoNotBlock(t *testing.T) {
	ctx := context.Background()
	m := newDocMock(t, "acct/db/busy")

	busy, err := m.container("acct/db/busy")
	require.NoError(t, err)

	busy.mu.Lock()
	defer busy.mu.Unlock()

	done := make(chan error, 1)
	go func() { done <- m.PutItem(ctx, docTable, doc("1", "x")) }()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("a write waits for the lock of another container")
	}
}

// writingSink writes back into the container from the trigger, which only works
// when the write that fired it holds no lock.
type writingSink struct {
	m     *Mock
	calls atomic.Int32
}

func (s *writingSink) DeliverCosmosFunctionTrigger(ctx context.Context, _, _ string, _ []byte) {
	if s.calls.Add(1) == 1 {
		_, _ = s.m.DeleteDocument(ctx, docTable, doc("1", ""), "")
	}
}

// TestTriggerFiresOnceAfterUnlock checks that a write fires the function
// trigger one time, a refused write never, and that the function may write.
func TestTriggerFiresOnceAfterUnlock(t *testing.T) {
	ctx := context.Background()
	m := newDocMock(t)
	sink := &writingSink{m: m}
	m.SetFunctionTriggerSink(sink)

	_, _, err := m.WriteDocument(ctx, docTable, doc("1", "x"), driver.CosmosCreate, "")
	require.NoError(t, err)
	assert.EqualValues(t, 1, sink.calls.Load())

	_, err = m.GetItem(ctx, docTable, doc("1", ""))
	require.True(t, cerrors.IsNotFound(err), "the function deleted the document: %v", err)

	_, _, err = m.WriteDocument(ctx, docTable, doc("1", "x"), driver.CosmosReplace, "")
	require.Error(t, err)
	assert.EqualValues(t, 1, sink.calls.Load())
}
