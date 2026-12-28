package cosmosdb

import (
	"context"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Query reads one page of a partition of the container or of an index, in sort
// key order (reversed for SortDescending). It reads only the page.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Query(ctx context.Context, input driver.QueryInput) (*driver.QueryResult, error) {
	return m.readPage(ctx, input.Table, func(td *tableData, live func(item map[string]any) bool) (*itemindex.Page, error) {
		view, ok := itemindex.Named(&td.config, input.IndexName)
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
				return live(item) && matchesKeyCondition(item, pkField, skField, &input.KeyCondition)
			},
		}, nil
	})
}

// Scan reads one page of the container in key order, keeping the items that
// match the filters. It reads only the page.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Scan(ctx context.Context, input driver.ScanInput) (*driver.QueryResult, error) {
	return m.readPage(ctx, input.Table, func(td *tableData, live func(item map[string]any) bool) (*itemindex.Page, error) {
		table := itemindex.Table(&td.config)

		return &itemindex.Page{
			View: table, StartKey: input.ExclusiveStartKey, Token: input.PageToken, Limit: input.Limit, KeyFields: table.Fields,
			Keep: func(item map[string]any) bool {
				return live(item) && matchesFilters(item, input.Filters)
			},
		}, nil
	})
}

// pagePlan describes the page to read. live reports whether an item it meets is
// not expired.
type pagePlan func(td *tableData, live func(item map[string]any) bool) (*itemindex.Page, error)

// readPage reads the page that plan describes for a container and meters it.
// It deletes the expired items it met.
func (m *Mock) readPage(ctx context.Context, table string, plan pagePlan) (*driver.QueryResult, error) {
	td, err := m.container(table)
	if err != nil {
		return nil, err
	}

	result, expired, err := m.readPageLocked(td, plan)
	if err != nil {
		return nil, err
	}

	m.reap(td, expired)
	m.emitMetric(ctx, table, map[string]float64{metricRequests: 1, metricRequestUnits: float64(len(result.Items))})

	return result, nil
}

func (m *Mock) readPageLocked(td *tableData, plan pagePlan) (result *driver.QueryResult, expired []string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	page, err := plan(td, func(item map[string]any) bool {
		if !m.isItemExpired(td, item) {
			return true
		}

		expired = append(expired, itemKey(&td.config, item))

		return false
	})
	if err != nil {
		return nil, nil, err
	}

	page.ItemKey = func(key map[string]any) string { return itemKey(&td.config, key) }

	result, err = itemindex.Read(td.items, page)

	return result, expired, err
}

func matchesKeyCondition(item map[string]any, pkField, skField string, cond *driver.KeyCondition) bool {
	if fmt.Sprintf("%v", item[pkField]) != fmt.Sprintf("%v", cond.PartitionVal) {
		return false
	}

	return cond.SortOp == "" || skField == "" ||
		applySortCondition(fmt.Sprintf("%v", item[skField]), cond.SortOp, fmt.Sprintf("%v", cond.SortVal), cond.SortValEnd)
}
