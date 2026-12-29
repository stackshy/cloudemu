package dynamodb

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

var _ driver.TableBatcher = (*Mock)(nil)

// The most entries one request may have, over all of its tables.
const (
	maxBatchWriteItems = 25
	maxBatchGetItems   = 100
)

// BatchWriteTables checks the whole BatchWriteItem request and then writes it.
func (m *Mock) BatchWriteTables(ctx context.Context, tables map[string][]driver.BatchWrite) error {
	total := 0
	for _, writes := range tables {
		total += len(writes)
	}

	if total > maxBatchWriteItems {
		return cerrors.New(cerrors.InvalidArgument, "1 validation error detected: Value at 'requestItems' failed to satisfy constraint: "+
			"Member must have length less than or equal to 25")
	}

	for table, writes := range tables {
		if err := m.checkBatchWrites(ctx, table, writes); err != nil {
			return err
		}
	}

	// The writes belong to one request: the scope makes them count once per
	// table, under Operation=BatchWriteItem.
	ctx, finish := driver.WithRequestScope(ctx, "BatchWriteItem")

	for table, writes := range tables {
		for _, w := range writes {
			if err := m.applyBatchWrite(ctx, table, w); err != nil {
				return err
			}
		}
	}

	finish()

	return nil
}

func (m *Mock) applyBatchWrite(ctx context.Context, table string, w driver.BatchWrite) error {
	switch {
	case w.Put != nil:
		return m.PutItem(ctx, table, w.Put)
	case w.Delete != nil:
		return m.DeleteItem(ctx, table, w.Delete)
	default:
		return nil
	}
}

// checkBatchWrites checks the entries of one table: each on its own, and that no
// two of them name the same item.
func (m *Mock) checkBatchWrites(ctx context.Context, table string, writes []driver.BatchWrite) error {
	var puts, deletes []map[string]any

	for _, w := range writes {
		switch {
		case w.Put != nil:
			puts = append(puts, w.Put)
		case w.Delete != nil:
			deletes = append(deletes, w.Delete)
		}
	}

	if err := m.ValidateBatchWrite(ctx, table, puts, deletes); err != nil {
		return err
	}

	cfg, err := m.DescribeTable(ctx, table)
	if err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(writes))

	for _, item := range append(puts, deletes...) {
		id := keyIdentity(cfg, item)
		if _, dup := seen[id]; dup {
			return cerrors.New(cerrors.InvalidArgument, "Provided list of item keys contains duplicates")
		}

		seen[id] = struct{}{}
	}

	return nil
}

// keyIdentity is the same text for two items with an equal primary key.
func keyIdentity(cfg *driver.TableConfig, item map[string]any) string {
	id := expr.CanonicalKey(item[cfg.PartitionKey])
	if cfg.SortKey != "" {
		id += "\x00" + expr.CanonicalKey(item[cfg.SortKey])
	}

	return id
}

// BatchGetTables reads the keys of every table of a BatchGetItem request.
//
//cloudemu:name BatchGetItems
func (m *Mock) BatchGetTables(ctx context.Context, tables map[string]driver.BatchGet) (map[string][]map[string]any, error) {
	total := 0
	for _, get := range tables {
		total += len(get.Keys)
	}

	if total > maxBatchGetItems {
		return nil, cerrors.New(cerrors.InvalidArgument, "Too many items requested for the BatchGetItem call")
	}

	out := make(map[string][]map[string]any, len(tables))

	for table, get := range tables {
		paths, err := expr.ParseProjection(get.Projection.Expression, get.Projection.Names)
		if err != nil {
			return nil, err
		}

		items, err := m.BatchGetItems(ctx, table, get.Keys)
		if err != nil {
			return nil, err
		}

		for i := range items {
			items[i] = expr.Project(items[i], paths)
		}

		out[table] = items
	}

	return out, nil
}

// TransactGet reads every item of a TransactGetItems request.
//
//cloudemu:name GetItem
func (m *Mock) TransactGet(ctx context.Context, reads []*driver.TransactGet) ([]map[string]any, error) {
	if len(reads) > maxTransactItems {
		return nil, cerrors.New(cerrors.InvalidArgument, "1 validation error detected: Value at 'transactItems' "+
			"failed to satisfy constraint: Member must have length less than or equal to 100")
	}

	// The reads count once per table, under Operation=TransactGetItems.
	ctx, finish := driver.WithRequestScope(ctx, "TransactGetItems")
	out := make([]map[string]any, len(reads))

	for i, read := range reads {
		if read == nil {
			continue
		}

		item, err := m.transactGetOne(ctx, read)
		if err != nil {
			return nil, err
		}

		out[i] = item
	}

	finish()

	return out, nil
}

// transactGetOne returns nil for a missing item. A missing table is an error.
func (m *Mock) transactGetOne(ctx context.Context, read *driver.TransactGet) (map[string]any, error) {
	paths, err := expr.ParseProjection(read.Projection.Expression, read.Projection.Names)
	if err != nil {
		return nil, err
	}

	if _, err = m.DescribeTable(ctx, read.Table); err != nil {
		return nil, err
	}

	item, err := m.GetItem(ctx, read.Table, read.Key)
	if cerrors.IsNotFound(err) {
		return nil, nil //nolint:nilnil // no item is an answer of its own
	}

	if err != nil {
		return nil, err
	}

	return expr.Project(item, paths), nil
}
