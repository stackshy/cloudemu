package dynamodb

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// preparePut validates an item about to be written and returns the normalized
// copy to store.
func preparePut(cfg *driver.TableConfig, item map[string]any) (map[string]any, error) {
	stored, err := normalizeItem(item)
	if err != nil {
		return nil, err
	}

	if err := validateItemKeys(*cfg, stored); err != nil {
		return nil, err
	}

	if err := validateItemSize(stored); err != nil {
		return nil, err
	}

	return stored, nil
}

func preparePuts(cfg *driver.TableConfig, items []map[string]any) ([]map[string]any, error) {
	out := make([]map[string]any, len(items))

	for i := range items {
		stored, err := preparePut(cfg, items[i])
		if err != nil {
			return nil, err
		}

		out[i] = stored
	}

	return out, nil
}

// prepareCondition validates a condition's ExpressionAttributeValues, after it
// turns a legacy Expected map into an expression.
func prepareCondition(cond driver.Condition) (driver.Condition, error) {
	if err := checkParameterMix(false, cond.Expected != nil, false, cond.Expression != ""); err != nil {
		return cond, err
	}

	normalize := normalizeExprValues

	// An invalid value of an Expected map is reported without a placeholder.
	if cond.Expected != nil {
		normalize = normalizeItem

		if err := expressExpected(&cond); err != nil {
			return cond, err
		}
	}

	values, err := normalize(cond.Values)
	cond.Values = values

	return cond, err
}

// prepareTransactOps validates the values of every transaction operation and
// returns a normalized copy of ops.
func prepareTransactOps(ops []driver.TransactOp) ([]driver.TransactOp, error) {
	out := make([]driver.TransactOp, len(ops))

	for i := range ops {
		op := ops[i]

		var err error

		if op.Condition, err = prepareCondition(op.Condition); err != nil {
			return nil, err
		}

		if op.ExprValues, err = normalizeExprValues(op.ExprValues); err != nil {
			return nil, err
		}

		if op.Item, err = normalizeItem(op.Item); err != nil {
			return nil, err
		}

		if op.Key, err = normalizeItem(op.Key); err != nil {
			return nil, err
		}

		out[i] = op
	}

	return out, nil
}

// ValidateBatchWrite checks one table's share of a BatchWriteItem before any of
// it is applied: DynamoDB rejects the whole request when one entry is invalid.
func (m *Mock) ValidateBatchWrite(_ context.Context, table string, puts, deletes []map[string]any) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[table]
	if !exists {
		return cerrors.Newf(cerrors.NotFound, "table %s not found", table)
	}

	if _, err := preparePuts(&td.config, puts); err != nil {
		return err
	}

	for _, key := range deletes {
		if err := validateKeySchema(td.config, key); err != nil {
			return err
		}
	}

	return nil
}
