package firestore

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// txRead makes one kind of read of testDoc and returns the token of the
// transaction it opened.
type txRead func(m *Mock, tx string, start *driver.FirestoreTransactionOptions) (string, error)

func txReads() map[string]txRead {
	ctx := context.Background()
	query := func(tx string, start *driver.FirestoreTransactionOptions) driver.FirestoreQuery {
		q := citiesQuery(nil)
		q.Transaction, q.NewTransaction = tx, start

		return q
	}
	run := func(change func(q *driver.FirestoreQuery)) txRead {
		return func(m *Mock, tx string, start *driver.FirestoreTransactionOptions) (string, error) {
			q := query(tx, start)
			change(&q)

			res, err := m.RunQuery(ctx, q)
			if err != nil {
				return "", err
			}

			return res.Transaction, nil
		}
	}

	return map[string]txRead{
		"documents": func(m *Mock, tx string, start *driver.FirestoreTransactionOptions) (string, error) {
			res, err := m.ReadDocuments(ctx, driver.FirestoreRead{
				Project: "p", Database: driver.FirestoreDefaultDatabase, Transaction: tx, NewTransaction: start,
				Documents: []driver.FirestoreDocument{testDoc},
			})
			if err != nil {
				return "", err
			}

			return res.Transaction, nil
		},
		"query":     run(func(*driver.FirestoreQuery) {}),
		"selection": run(func(q *driver.FirestoreQuery) { q.Select = []string{fieldName} }),
		"group":     run(func(q *driver.FirestoreQuery) { q.From[0].AllDescendants = true }),
		"aggregation": func(m *Mock, tx string, start *driver.FirestoreTransactionOptions) (string, error) {
			res, err := m.RunAggregationQuery(ctx, query(tx, start), []driver.FirestoreAggregation{{Kind: driver.FirestoreCount}})
			if err != nil {
				return "", err
			}

			return res.Transaction, nil
		},
	}
}

func touch(t *testing.T, m *Mock) {
	t.Helper()

	_, err := commitWrites(m, "", set(testDoc, map[string]any{"n": int64(1)}))
	require.NoError(t, err)
}

func requireAborted(t *testing.T, m *Mock, tx string) {
	t.Helper()

	_, err := commitWrites(m, tx, set(testDoc, nil))
	requireRefusal(t, err, cerrors.Aborted, "cities/SF")
}

func TestReadStartsTransaction(t *testing.T) {
	for name, read := range txReads() {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			touch(t, m)

			tx, err := read(m, "", &driver.FirestoreTransactionOptions{})
			require.NoError(t, err)
			require.NotEmpty(t, tx)

			again, err := read(m, tx, nil)
			require.NoError(t, err)
			assert.Empty(t, again, "a read in an open transaction opened none")

			_, err = commitWrites(m, tx, set(testDoc, nil))
			require.NoError(t, err)

			tx, err = read(m, "", &driver.FirestoreTransactionOptions{})
			require.NoError(t, err)
			touch(t, m)
			requireAborted(t, m, tx)
		})
	}
}

func TestReadInTransactionRecords(t *testing.T) {
	for name, read := range txReads() {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			touch(t, m)

			tx := begin(t, m)
			_, err := read(m, tx, nil)
			require.NoError(t, err)
			touch(t, m)
			requireAborted(t, m, tx)

			_, err = read(m, tx, nil)
			requireRefusal(t, err, cerrors.InvalidArgument, "no longer valid")
		})
	}
}

func TestRefusedReadStartsNoTransaction(t *testing.T) {
	ctx := context.Background()
	start := &driver.FirestoreTransactionOptions{}

	for name, read := range txReads() {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()

			_, err := read(m, "bogus", start)
			requireRefusal(t, err, cerrors.InvalidArgument, "Only one of transaction and newTransaction")
			assert.Empty(t, m.transactions)
		})
	}

	m := newTestMock()
	q := citiesQuery(nil)
	q.NewTransaction = start

	_, err := m.RunAggregationQuery(ctx, q, make([]driver.FirestoreAggregation, 1))
	requireRefusal(t, err, cerrors.InvalidArgument, "must set one of count/sum/avg")

	q.Limit = -1
	_, err = m.RunQuery(ctx, q)
	requireRefusal(t, err, cerrors.InvalidArgument, "must not be negative")

	_, err = m.ReadDocuments(ctx, driver.FirestoreRead{
		Project: "p", Database: "none", NewTransaction: start,
	})
	requireRefusal(t, err, cerrors.NotFound, "does not exist")

	_, err = m.BeginReadOnlyTransaction(ctx, "p", "none")
	requireRefusal(t, err, cerrors.NotFound, "does not exist")

	assert.Empty(t, m.transactions)
}

// TestTransactionKeepsFirstRead changes a document between two reads of it in
// one transaction. The second read does not hide the change.
func TestTransactionKeepsFirstRead(t *testing.T) {
	for name, read := range txReads() {
		for _, existed := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				m := newTestMock()
				if existed {
					touch(t, m)
				}

				tx := begin(t, m)
				readDocs(t, m, tx, testDoc)
				touch(t, m)

				_, err := read(m, tx, nil)
				require.NoError(t, err)
				requireAborted(t, m, tx)
			})
		}
	}
}

// TestReadOnlyTransactionRecordsNothing also checks that a read-only
// transaction commits without writes and is refused with them.
func TestReadOnlyTransactionRecordsNothing(t *testing.T) {
	ctx := context.Background()

	for name, read := range txReads() {
		t.Run(name, func(t *testing.T) {
			m := newTestMock()
			touch(t, m)

			open := func() []string {
				begun, err := m.BeginReadOnlyTransaction(ctx, "p", driver.FirestoreDefaultDatabase)
				require.NoError(t, err)

				started, err := read(m, "", &driver.FirestoreTransactionOptions{ReadOnly: true})
				require.NoError(t, err)
				require.NotEmpty(t, started)

				for _, tx := range []string{begun, started} {
					_, err = read(m, tx, nil)
					require.NoError(t, err)
					assert.Empty(t, m.transactions[tx].reads)
				}

				return []string{begun, started}
			}

			empty, writing := open(), open()

			touch(t, m)

			for _, tx := range empty {
				_, err := commitWrites(m, tx)
				assert.NoError(t, err)
			}

			before := readDocs(t, m, "", testDoc).Items

			for _, tx := range writing {
				_, err := commitWrites(m, tx, set(testDoc, map[string]any{"n": int64(9)}))
				requireRefusal(t, err, cerrors.InvalidArgument, "Cannot modify entities in a read-only transaction.")
			}

			assert.Equal(t, before, readDocs(t, m, "", testDoc).Items, "a refused commit changed the document")
		})
	}
}
