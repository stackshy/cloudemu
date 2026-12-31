package dynamodb

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/itemindex"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// Query reads one page of a partition of the table or of a secondary index,
// in sort key order (reversed for SortDescending): it seeks to the partition,
// or to ExclusiveStartKey, and reads only the page.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) Query(ctx context.Context, input driver.QueryInput) (*driver.QueryResult, error) {
	if err := validateSelect(input.Select, input.IndexName, input.ProjectionRequested); err != nil {
		return nil, err
	}

	return m.readTable(ctx, input.Table, opQuery, func(td *tableData) (*driver.QueryResult, error) {
		return m.query(td, &input)
	})
}

// readTable runs one Query or Scan page on the named table and meters it.
func (m *Mock) readTable(
	ctx context.Context, table, op string, read func(td *tableData) (*driver.QueryResult, error),
) (*driver.QueryResult, error) {
	start := m.opts.Clock.Now()

	m.mu.RLock()
	td, exists := m.tables[table]
	m.mu.RUnlock()

	if !exists {
		return nil, cerrors.Newf(cerrors.NotFound, "table %s not found", table)
	}

	result, err := read(td)
	if err != nil {
		return nil, err
	}

	m.emitReadMetrics(ctx, table, op, float64(len(result.Items)), len(result.Items), start)

	return result, nil
}

func (m *Mock) query(td *tableData, input *driver.QueryInput) (*driver.QueryResult, error) {
	node, err := prepareQuery(input)
	if err != nil {
		return nil, err
	}

	pkField, skField, err := resolveKeyFields(td, input.IndexName)
	if err != nil {
		return nil, err
	}

	view, _ := itemindex.Named(&td.config, input.IndexName) // resolveKeyFields found it

	// The continuation key carries the table keys, plus the index keys for an
	// index query, like the real service.
	keyFields := []string{td.config.PartitionKey, td.config.SortKey}
	if input.IndexName != "" {
		keyFields = append(keyFields, pkField, skField)
	}

	// Page the key-matched items first. AWS reads up to Limit items and only
	// then applies the FilterExpression, so LastEvaluatedKey points at the
	// last item read whenever more key-matched items remain, even if the
	// filter drops every item of the page.
	result, err := itemindex.Read(td.items, &itemindex.Page{
		View: view, Prefix: itemindex.Key(input.KeyCondition.PartitionVal),
		StartKey: input.ExclusiveStartKey, Token: input.PageToken, Desc: input.SortDescending, Limit: input.Limit,
		KeyFields: keyFields, ItemKey: td.keyOf,
		Keep: func(it map[string]any) bool {
			return !m.isItemExpired(td, it) && matchesKeyCondition(it, pkField, skField, input)
		},
	})
	if err != nil {
		return nil, err
	}

	return result, finishPage(result, node, input.Filters, td.config, input.IndexName, input.ProjectionRequested)
}

// keyOf returns the key of it in the table's item store.
func (td *tableData) keyOf(it map[string]any) string { return itemKey(td.config, it) }

// finishPage applies the FilterExpression (or legacy Filters) to the items a
// page read and trims them to the index projection. ScannedCount is the
// number of items read, before the filter.
//
// A GSI only exposes the index's projected attributes; an LSI with no
// ProjectionExpression defaults to ALL_PROJECTED_ATTRIBUTES. When one is
// supplied, an LSI can fetch non-projected base-table attributes, so the
// full base item is left for the wire layer.
//
//nolint:gocritic // hugeParam: the table config is read where it lives.
func finishPage(result *driver.QueryResult, node expr.Node, legacy []driver.ScanFilter, cfg driver.TableConfig,
	indexName string, projectionRequested bool,
) error {
	result.ScannedCount = len(result.Items)

	if err := applyFilter(node, legacy, result); err != nil {
		return err
	}

	if attrs, filtered := indexProjection(cfg, indexName, projectionRequested); filtered {
		for i, it := range result.Items {
			result.Items[i] = projectToIndex(it, attrs)
		}
	}

	return nil
}

// The Select modes of Query and Scan.
const (
	selectAllAttributes      = "ALL_ATTRIBUTES"
	selectAllProjected       = "ALL_PROJECTED_ATTRIBUTES"
	selectSpecificAttributes = "SPECIFIC_ATTRIBUTES"
	selectCount              = "COUNT"
)

// validateSelect enforces the DynamoDB rules relating a Query/Scan Select mode
// to ProjectionExpression and index use. An empty Select is always valid.
//   - SPECIFIC_ATTRIBUTES requires a ProjectionExpression.
//   - ALL_PROJECTED_ATTRIBUTES is only valid on an index query/scan.
//   - A ProjectionExpression may only accompany SPECIFIC_ATTRIBUTES (so
//     ALL_ATTRIBUTES/COUNT/ALL_PROJECTED_ATTRIBUTES with one is invalid).
func validateSelect(sel, indexName string, hasProj bool) error {
	up := strings.ToUpper(sel)

	switch up {
	case "", selectCount, selectAllAttributes, selectSpecificAttributes, selectAllProjected:
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "Unknown value for Select: %s", sel)
	}

	if up == selectSpecificAttributes && !hasProj {
		return cerrors.New(cerrors.InvalidArgument,
			"Select type SPECIFIC_ATTRIBUTES requires a ProjectionExpression to be specified")
	}

	if up == selectAllProjected && indexName == "" {
		return cerrors.New(cerrors.InvalidArgument,
			"Select type ALL_PROJECTED_ATTRIBUTES is only valid when querying or scanning an index")
	}

	if hasProj && up != "" && up != selectSpecificAttributes {
		return cerrors.New(cerrors.InvalidArgument,
			"Cannot specify both ProjectionExpression and Select, unless Select is SPECIFIC_ATTRIBUTES")
	}

	return nil
}
