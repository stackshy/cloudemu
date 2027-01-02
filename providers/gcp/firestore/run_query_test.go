package firestore

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

func compare(path, op string, v any) driver.FirestoreFilter {
	return driver.FirestoreFilter{Kind: driver.FirestoreCompare, Op: op, Path: path, Value: v}
}

func citiesQuery(where *driver.FirestoreFilter) driver.FirestoreQuery {
	return driver.FirestoreQuery{
		Project: "p", Database: driver.FirestoreDefaultDatabase, Where: where,
		From: []driver.FirestoreCollectionSelector{{CollectionID: "cities"}},
	}
}

func foundIDs(res *driver.FirestoreQueryResult) []string {
	var out []string
	for i := range res.Documents {
		out = append(out, res.Documents[i].Collection+"/"+res.Documents[i].ID)
	}

	return out
}

func requireRefusal(t *testing.T, err error, code cerrors.Code, msg string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, code, cerrors.GetCode(err), err)
	assert.Contains(t, cerrors.Message(err), msg)
}

func TestRunQueryRefusals(t *testing.T) {
	m := newTestMock()
	one, eleven, many := []any{int64(1)}, make([]any, 11), make([]any, 31)

	for name, tc := range map[string]struct {
		change func(q *driver.FirestoreQuery)
		want   string
	}{
		"no from":        {func(q *driver.FirestoreQuery) { q.From = nil }, "from clause required"},
		"negative limit": {func(q *driver.FirestoreQuery) { q.Limit = -1 }, "must not be negative"},
		"long cursor": {
			func(q *driver.FirestoreQuery) { q.EndAt = &driver.FirestoreCursor{Values: []any{"a", "b"}} }, "too many values",
		},
		"disjunctions":     {filtered(compare("a", "IN", many)), "maximum of 30 disjunctions"},
		"not-in values":    {filtered(compare("a", "NOT_IN", eleven)), "up to 10 comparison values"},
		"two negations":    {filtered(compare("a", "NOT_EQUAL", 1), compare("b", "NOT_IN", one)), "Only a single"},
		"not-in with in":   {filtered(compare("a", "IN", one), compare("b", "NOT_IN", one)), "cannot be combined"},
		"empty list":       {filtered(compare("a", "IN", []any{})), "require a non-empty array"},
		"unknown operator": {filtered(compare("a", "BAD", one)), `unsupported filter op "BAD"`},
		"name is no reference": {
			filtered(compare(fieldName, "EQUAL", "cities/SF")), "must be a document reference",
		},
		"name of another database": {
			filtered(compare(fieldName, "EQUAL", firestorevalue.Reference("projects/p/databases/other/documents/c/d"))),
			"does not belong to database",
		},
		"unknown composite": {
			func(q *driver.FirestoreQuery) {
				q.Where = &driver.FirestoreFilter{Kind: driver.FirestoreComposite, Op: "XOR"}
			}, `unsupported composite op "XOR"`,
		},
		"unknown unary": {
			func(q *driver.FirestoreQuery) {
				q.Where = &driver.FirestoreFilter{Kind: driver.FirestoreUnary, Op: "IS_NAN", Path: "a"}
			}, `unsupported unary op "IS_NAN"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			q := citiesQuery(nil)
			tc.change(&q)

			_, err := m.RunQuery(context.Background(), q)
			requireRefusal(t, err, cerrors.InvalidArgument, tc.want)
		})
	}
}

// filtered joins filters with AND.
func filtered(filters ...driver.FirestoreFilter) func(q *driver.FirestoreQuery) {
	return func(q *driver.FirestoreQuery) {
		q.Where = &driver.FirestoreFilter{Kind: driver.FirestoreComposite, Op: "AND", Filters: filters}
	}
}

func TestQueryDocuments(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	_, err := commitWrites(m, "",
		set(driver.FirestoreDocument{Collection: "cities", ID: "a"}, map[string]any{"n": int64(1), "x": map[string]any{"y": "z"}}),
		set(driver.FirestoreDocument{Collection: "cities", ID: "b"}, map[string]any{"n": int64(2)}),
		set(driver.FirestoreDocument{Collection: "cities", ID: "c"}, map[string]any{"n": 1.5}),
		set(driver.FirestoreDocument{Collection: "land/x/cities", ID: "d"}, map[string]any{"n": int64(4)}),
	)
	require.NoError(t, err)

	where := compare("n", "GREATER_THAN", int64(1))
	q := citiesQuery(&where)
	q.Select = []string{"x"}

	res, err := m.RunQuery(ctx, q)
	require.NoError(t, err)
	assert.Equal(t, []string{"cities/c", "cities/b"}, foundIDs(res))
	assert.NotContains(t, res.Documents[0].Item, "n")
	assert.NotContains(t, res.Documents[0].Item, fieldCollPath)
	assert.NotContains(t, res.Documents[0].Item, fieldNameKey)

	group := citiesQuery(nil)
	group.From[0].AllDescendants = true

	res, err = m.RunQuery(ctx, group)
	require.NoError(t, err)
	assert.Equal(t, []string{"cities/a", "cities/b", "cities/c", "land/x/cities/d"}, foundIDs(res))

	upTo := int64(2)
	sums, err := m.RunAggregationQuery(ctx, group, []driver.FirestoreAggregation{
		{Kind: driver.FirestoreCount}, {Kind: driver.FirestoreCount, UpTo: &upTo},
		{Kind: driver.FirestoreSum, Path: "n"}, {Kind: driver.FirestoreAvg, Path: "none"},
	})
	require.NoError(t, err)
	assert.Equal(t, []any{int64(4), int64(2), 8.5, nil}, sums.Values)

	names, err := m.PartitionQuery(ctx, group, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"projects/p/databases/(default)/documents/cities/c"}, names)

	list := driver.FirestoreList{
		Project: "p", Database: driver.FirestoreDefaultDatabase, Collection: "cities", Limit: 2,
		OrderBy: []driver.FirestoreOrder{{Path: "n", Descending: true}},
	}

	page, err := m.ListOrdered(ctx, list)
	require.NoError(t, err)
	assert.Equal(t, []any{1.5, "c"}, page.Next)

	list.After = page.Next
	page, err = m.ListOrdered(ctx, list)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "a", page.Items[0][firestorevalue.KeyID])
	assert.Nil(t, page.Next)
}

func TestAggregationAndPartitionRefusals(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	q := citiesQuery(nil)

	_, err := m.RunAggregationQuery(ctx, q, nil)
	requireRefusal(t, err, cerrors.InvalidArgument, "at least one aggregation required")

	_, err = m.RunAggregationQuery(ctx, q, make([]driver.FirestoreAggregation, 1))
	requireRefusal(t, err, cerrors.InvalidArgument, "must set one of count/sum/avg")

	_, err = m.PartitionQuery(ctx, q, 2)
	requireRefusal(t, err, cerrors.InvalidArgument, "requires a collection group query")

	q.From[0].AllDescendants = true

	_, err = m.PartitionQuery(ctx, q, 0)
	requireRefusal(t, err, cerrors.InvalidArgument, "partitionCount must be positive")

	q.Select = []string{}
	_, err = m.PartitionQuery(ctx, q, 2)
	requireRefusal(t, err, cerrors.InvalidArgument, "does not support filters")

	q.Select, q.OrderBy = nil, []driver.FirestoreOrder{{Path: "a"}}
	_, err = m.PartitionQuery(ctx, q, 2)
	requireRefusal(t, err, cerrors.InvalidArgument, "only supports ordering by __name__")
}

// TestDocumentCallsCheckDatabaseAndNames proves that a refused write keeps the
// transaction it would have ended.
func TestDocumentCallsCheckDatabaseAndNames(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	write := []driver.FirestoreWrite{{Name: "projects/p/databases/other/documents/c/d"}}

	for name, call := range map[string]func(database string) error{
		"begin": func(db string) error { _, err := m.BeginTransaction(ctx, "p", db); return err },
		"commit": func(db string) error {
			_, err := m.Commit(ctx, driver.FirestoreCommit{Project: "p", Database: db})
			return err
		},
		"batch": func(db string) error { _, err := m.BatchWrite(ctx, "p", db, nil); return err },
		"read": func(db string) error {
			_, err := m.ReadDocuments(ctx, driver.FirestoreRead{Project: "p", Database: db})
			return err
		},
		"list": func(db string) error {
			_, err := m.ListOrdered(ctx, driver.FirestoreList{Project: "p", Database: db})
			return err
		},
	} {
		requireRefusal(t, call("none"), cerrors.NotFound, "The database none does not exist for project p")

		if err := call(driver.FirestoreDefaultDatabase); err != nil {
			assert.NotContains(t, err.Error(), "does not exist for", name)
		}
	}

	tx := begin(t, m)

	_, err := commitWrites(m, tx, write...)
	requireRefusal(t, err, cerrors.InvalidArgument, "does not belong to database")

	_, err = commitWrites(m, tx)
	require.NoError(t, err)

	_, err = m.BatchWrite(ctx, "p", driver.FirestoreDefaultDatabase, write)
	requireRefusal(t, err, cerrors.InvalidArgument, "does not belong to database")

	_, err = m.ReadDocuments(ctx, driver.FirestoreRead{
		Project: "p", Database: driver.FirestoreDefaultDatabase, Names: []string{"projects/p/databases/(default)/documents/c"},
	})
	requireRefusal(t, err, cerrors.InvalidArgument, "missing document id in name")
}

func TestAggregationDefaultAliases(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	count := driver.FirestoreAggregation{Kind: driver.FirestoreCount}
	named := driver.FirestoreAggregation{Kind: driver.FirestoreCount, Alias: "n"}

	aggregations := []driver.FirestoreAggregation{count, named, count}
	res, err := m.RunAggregationQuery(ctx, citiesQuery(nil), aggregations)
	require.NoError(t, err)
	assert.Equal(t, []string{"field_1", "n", "field_2"}, res.Aliases)
	assert.Empty(t, aggregations[0].Alias, "the caller's slice must not change")

	named.Alias = "field_1"
	_, err = m.RunAggregationQuery(ctx, citiesQuery(nil), []driver.FirestoreAggregation{named, count})
	requireRefusal(t, err, cerrors.InvalidArgument, "not unique")
}
