package dynamodb

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Scan reads one page of the table in key order from the table's order
// index, starting after ExclusiveStartKey, so a page reads only its items.
// An index scan visits the items carrying the index's partition key (a
// sparse index), still in table key order.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Scan(ctx context.Context, input driver.ScanInput) (*driver.QueryResult, error) {
	return m.readTable(ctx, input.Table, opScan, func(td *tableData) (*driver.QueryResult, error) {
		return m.scan(td, td.order, &input)
	})
}

// scan runs a Scan over idx, the table's order index.
func (m *Mock) scan(td *tableData, idx orderIndex, input *driver.ScanInput) (*driver.QueryResult, error) {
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

	table := indexNamed(&td.config, "")

	from, err := pageStart(td, table, indexSep, input.PageToken, input.ExclusiveStartKey, false)
	if err != nil {
		return nil, err
	}

	// Page first, then filter: AWS reads up to Limit items and applies the
	// FilterExpression to that window (see query).
	result := readPage(td, idx, &pageRead{
		view: table, prefix: indexSep, from: from, limit: input.Limit,
		keyFields: []string{td.config.PartitionKey, td.config.SortKey}, token: len(input.ExclusiveStartKey) == 0,
		keep: m.scanKeeps(td, idxPK, input),
	})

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
