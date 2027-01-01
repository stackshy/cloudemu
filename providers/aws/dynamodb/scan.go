package dynamodb

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Scan reads one page of the table in key order, starting after
// ExclusiveStartKey, so a page reads only its items.
// An index scan visits the items carrying the index's partition key (a
// sparse index), still in table key order.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Scan(ctx context.Context, input driver.ScanInput) (*driver.QueryResult, error) {
	if err := validateSelect(input.Select, input.IndexName, input.ProjectionRequested); err != nil {
		return nil, err
	}

	return m.readTable(ctx, input.Table, opScan, func(td *tableData) (*driver.QueryResult, error) {
		return m.scan(td, &input)
	})
}

func (m *Mock) scan(td *tableData, input *driver.ScanInput) (*driver.QueryResult, error) {
	node, err := compileScanFilter(input)
	if err != nil {
		return nil, err
	}

	if segErr := validateScanSegments(input.Segment, input.TotalSegments); segErr != nil {
		return nil, segErr
	}

	// Resolving the index partition key also checks that the index exists.
	idxPK, err := resolveScanIndexPK(td, input.IndexName)
	if err != nil {
		return nil, err
	}

	// Page first, then filter: AWS reads up to Limit items and applies the
	// FilterExpression to that window (see query).
	result, err := itemindex.Read(td.items, &itemindex.Page{
		View: itemindex.Table(&td.config), StartKey: input.ExclusiveStartKey, Token: input.PageToken, Limit: input.Limit,
		KeyFields: []string{td.config.PartitionKey, td.config.SortKey}, ItemKey: td.keyOf,
		Keep: m.scanKeeps(td, idxPK, input),
	})
	if err != nil {
		return nil, err
	}

	return result, finishPage(result, node, input.Filters, td.config, input.IndexName, input.ProjectionRequested)
}

// scanKeeps returns the items a scan reads: live ones, holding the index
// partition key for an index scan, in the requested parallel scan segment.
func (m *Mock) scanKeeps(td *tableData, idxPK string, input *driver.ScanInput) func(map[string]any) bool {
	return func(it map[string]any) bool {
		if m.isItemExpired(td, it) {
			return false
		}

		if _, ok := it[idxPK]; idxPK != "" && !ok {
			return false
		}

		return itemInSegment(itemKey(td.config, it), input.Segment, input.TotalSegments)
	}
}
