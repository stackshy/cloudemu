package firestore

import (
	"context"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Query reads one page of a partition of the collection or of an index, in sort
// key order (reversed for SortDescending). It reads only the page.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Query(ctx context.Context, input driver.QueryInput) (*driver.QueryResult, error) {
	return m.readPage(ctx, input.Table, func(cd *collectionData) (*itemindex.Page, error) {
		view, ok := itemindex.Named(&cd.config, input.IndexName)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "index %s not found", input.IndexName)
		}

		pkField, skField := view.Fields[0], view.Fields[1]

		// The continuation key of an index query carries the table keys and
		// the index keys, like the real service: the fields of the view.
		return &itemindex.Page{
			View: view, Prefix: itemindex.Key(input.KeyCondition.PartitionVal), StartKey: input.ExclusiveStartKey,
			Token: input.PageToken, Desc: input.SortDescending, Limit: input.Limit, KeyFields: view.Fields,
			Keep: func(item map[string]any) bool {
				return !m.isItemExpired(cd, item) && matchesKeyCondition(item, pkField, skField, &input.KeyCondition)
			},
		}, nil
	})
}

// Scan reads one page of the collection in key order, keeping the items that
// match the filters. It reads only the page.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Scan(ctx context.Context, input driver.ScanInput) (*driver.QueryResult, error) {
	return m.readPage(ctx, input.Table, func(cd *collectionData) (*itemindex.Page, error) {
		table := itemindex.Table(&cd.config)

		return &itemindex.Page{
			View: table, StartKey: input.ExclusiveStartKey, Token: input.PageToken, Limit: input.Limit, KeyFields: table.Fields,
			Keep: func(item map[string]any) bool {
				return !m.isItemExpired(cd, item) && matchesFilters(item, input.Filters)
			},
		}, nil
	})
}

// readPage reads the page that plan describes for a collection and meters it.
func (m *Mock) readPage(
	ctx context.Context, table string, plan func(cd *collectionData) (*itemindex.Page, error),
) (*driver.QueryResult, error) {
	result, err := m.readPageLocked(table, plan)
	if err != nil {
		return nil, err
	}

	m.emitMetric(ctx, "document/read_count", float64(len(result.Items)), map[string]string{labelCollection: table})

	return result, nil
}

func (m *Mock) readPageLocked(table string, plan func(cd *collectionData) (*itemindex.Page, error)) (*driver.QueryResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cd, exists := m.collections[table]
	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "collection %s not found", table)
	}

	page, err := plan(cd)
	if err != nil {
		return nil, err
	}

	page.ItemKey = func(key map[string]any) string { return docKey(cd.config, key) }

	return itemindex.Read(cd.items, page)
}

func matchesKeyCondition(item map[string]any, pkField, skField string, cond *driver.KeyCondition) bool {
	if fmt.Sprintf("%v", item[pkField]) != fmt.Sprintf("%v", cond.PartitionVal) {
		return false
	}

	return cond.SortOp == "" || skField == "" ||
		applySortCondition(fmt.Sprintf("%v", item[skField]), cond.SortOp, fmt.Sprintf("%v", cond.SortVal), cond.SortValEnd)
}
