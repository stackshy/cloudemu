package firestore

import (
	"context"
	"maps"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// wholeCollection asks Scan for every document; its zero limit is one page.
const wholeCollection = 1 << 30

// RunQuery implements driver.FirestoreDocuments.
//
//nolint:gocritic // hugeParam: the query is a value like every other driver input.
func (m *Mock) RunQuery(ctx context.Context, query driver.FirestoreQuery) (*driver.FirestoreQueryResult, error) {
	items, err := m.matches(ctx, &query)
	if err != nil {
		return nil, err
	}

	res := &driver.FirestoreQueryResult{Documents: make([]driver.FirestoreFound, len(items)), ReadTime: m.ReadTime()}

	for i, item := range items {
		doc := driver.FirestoreDocument{}
		doc.Collection, _ = item[fieldCollPath].(string)
		doc.ID, _ = item[firestorevalue.KeyID].(string)

		delete(item, fieldCollPath)
		delete(item, fieldNameKey)

		res.Documents[i] = driver.FirestoreFound{FirestoreDocument: doc, Item: item}
	}

	return res, nil
}

// matches checks a query and returns copies of the documents it selects, each
// with its collection under fieldCollPath.
func (m *Mock) matches(ctx context.Context, q *driver.FirestoreQuery) ([]map[string]any, error) {
	if err := m.CheckDatabase(q.Project, q.Database); err != nil {
		return nil, err
	}

	if len(q.From) == 0 {
		return nil, errNoFrom()
	}

	if err := validateQuery(q); err != nil {
		return nil, err
	}

	if err := validateNameRefs(q); err != nil {
		return nil, err
	}

	node, err := buildFilterNode(q.Where)
	if err != nil {
		return nil, err
	}

	items, err := m.selected(ctx, q)
	if err != nil {
		return nil, err
	}

	items, err = filterDocuments(items, node)
	if err != nil {
		return nil, err
	}

	return shapeResults(items, q), nil
}

func errNoFrom() error { return cerrors.New(cerrors.InvalidArgument, "from clause required") }

// selected returns copies of the documents of the collections a query names.
func (m *Mock) selected(ctx context.Context, q *driver.FirestoreQuery) ([]map[string]any, error) {
	id := q.From[0].CollectionID
	if !q.From[0].AllDescendants {
		return m.collectionItems(ctx, q, joinPath(q.Parent, id))
	}

	tables, err := m.ListTables(ctx)
	if err != nil {
		return nil, err
	}

	prefix := databaseKey(q.Project, q.Database) + tableSep

	var items []map[string]any

	for _, table := range tables {
		coll, ok := strings.CutPrefix(table, prefix)
		if !ok || coll[strings.LastIndex(coll, "/")+1:] != id || (q.Parent != "" && !strings.HasPrefix(coll, q.Parent+"/")) {
			continue
		}

		found, err := m.collectionItems(ctx, q, coll)
		if err != nil {
			return nil, err
		}

		items = append(items, found...)
	}

	return items, nil
}

// collectionItems returns copies of the documents of one collection, tagged
// with where each belongs. One that was never written is empty.
func (m *Mock) collectionItems(ctx context.Context, q *driver.FirestoreQuery, coll string) ([]map[string]any, error) {
	res, err := m.Scan(ctx, driver.ScanInput{Table: tableName(databaseKey(q.Project, q.Database), coll), Limit: wholeCollection})
	if err != nil {
		if cerrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, err
	}

	out := make([]map[string]any, len(res.Items))

	for i, item := range res.Items {
		id, _ := item[firestorevalue.KeyID].(string)

		out[i] = maps.Clone(item)
		out[i][fieldCollPath], out[i][fieldNameKey] = coll, nameKey(joinPath(coll, id))
	}

	return out, nil
}

// filterDocuments keeps the items matching node (a nil node matches all).
func filterDocuments(items []map[string]any, node expr.Node) ([]map[string]any, error) {
	if node == nil {
		return items, nil
	}

	out := make([]map[string]any, 0, len(items))

	for _, item := range items {
		ok, err := expr.Eval(node, item)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, item)
		}
	}

	return out, nil
}

// PartitionQuery implements driver.FirestoreDocuments.
//
//nolint:gocritic // hugeParam: the query is a value like every other driver input.
func (m *Mock) PartitionQuery(ctx context.Context, query driver.FirestoreQuery, count int) ([]string, error) {
	if err := m.CheckDatabase(query.Project, query.Database); err != nil {
		return nil, err
	}

	if err := validatePartitionQuery(&query, count); err != nil {
		return nil, err
	}

	items, err := m.selected(ctx, &query)
	if err != nil {
		return nil, err
	}

	sort.Slice(items, func(i, j int) bool { return compareNames(itemName(items[i]), itemName(items[j])) < 0 })

	var out []string

	n := min(count, len(items)-1)
	for i := 1; i <= n; i++ {
		out = append(out, driver.FirestoreDatabaseName(query.Project, query.Database)+"/documents/"+itemName(items[i*len(items)/(n+1)]))
	}

	return out, nil
}

func validatePartitionQuery(q *driver.FirestoreQuery, count int) error {
	switch {
	case count <= 0:
		return cerrors.New(cerrors.InvalidArgument, "partitionCount must be positive")
	case len(q.From) != 1 || !q.From[0].AllDescendants:
		return cerrors.New(cerrors.InvalidArgument, "partitionQuery requires a collection group query (allDescendants)")
	case hasUnpartitionableClause(q):
		return cerrors.New(cerrors.InvalidArgument, "partitionQuery does not support filters, limits, offsets, cursors or projections")
	}

	for _, o := range q.OrderBy {
		if o.Path != fieldName || o.Descending {
			return cerrors.New(cerrors.InvalidArgument, "partitionQuery only supports ordering by __name__ ascending")
		}
	}

	return nil
}

func hasUnpartitionableClause(q *driver.FirestoreQuery) bool {
	bounded := q.StartAt != nil || q.EndAt != nil || q.Limit != 0 || q.Offset != 0

	return bounded || q.Where != nil || q.Select != nil
}

// ListOrdered implements driver.FirestoreDocuments.
//
//nolint:gocritic // hugeParam: the list is a value like every other driver input.
func (m *Mock) ListOrdered(ctx context.Context, list driver.FirestoreList) (*driver.FirestoreListResult, error) {
	if err := m.CheckDatabase(list.Project, list.Database); err != nil {
		return nil, err
	}

	res, err := m.Scan(ctx, driver.ScanInput{
		Table: tableName(databaseKey(list.Project, list.Database), list.Collection), Limit: wholeCollection,
	})
	if err != nil {
		return nil, err
	}

	keys := append(append([]driver.FirestoreOrder{}, list.OrderBy...), driver.FirestoreOrder{Path: fieldName})
	items := res.Items

	applyOrderBy(items, keys)

	if len(list.After) > 0 {
		items = applyCursor(items, keys, &driver.FirestoreCursor{Values: list.After}, true)
	}

	out := &driver.FirestoreListResult{Items: items}

	if size := pagination.Limit(list.Limit); len(items) > size {
		out.Items = items[:size]

		for _, k := range keys {
			out.Next = append(out.Next, resolveField(items[size-1], k.Path))
		}
	}

	return out, nil
}
