package dynamodb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// transactIdempotencyWindow is how long a TransactWriteItems ClientRequestToken
// is remembered so a retry with the same token is treated as a replay rather
// than a second application (real DynamoDB uses ~10 minutes).
const transactIdempotencyWindow = 10 * time.Minute

// txIdempotencyRecord is a remembered ClientRequestToken: the fingerprint of the
// request it first committed and when, so a replay with a matching body is a
// no-op while a different body with the same token is a parameter mismatch.
type txIdempotencyRecord struct {
	fingerprint string
	storedAt    time.Time
}

// This file holds the ATOMIC conditional-write and transaction primitives. The
// wire handler must NOT evaluate a ConditionExpression with a standalone GetItem
// and then issue the mutation as a separate call. Dropping the table lock in
// between opens a TOCTOU window where two concurrent conditional writes on one
// key both succeed. Each method here evaluates the condition and applies the
// write under a SINGLE hold of m.mu, so no concurrent writer can interleave.
//
// PutItem/DeleteItem/UpdateItem delegate to these with an empty Condition, so the
// unconditional and conditional paths share one implementation.

// evalCondition parses (reusing expr.ParseCondition, so there is no duplicated
// parser) and evaluates a ConditionExpression against the current stored item.
// An empty expression always passes. A missing item is evaluated against an
// empty item so attribute_not_exists is true and attribute_exists is false,
// matching DynamoDB create-if-absent semantics.
func evalCondition(cond driver.Condition, existing map[string]any) (bool, error) {
	if strings.TrimSpace(cond.Expression) == "" {
		return true, nil
	}

	node, err := expr.ParseCondition(cond.Expression, cond.Names, cond.Values)
	if err != nil {
		return false, err
	}

	if existing == nil {
		existing = map[string]any{}
	}

	return expr.Eval(node, existing)
}

// condExisting returns the item to evaluate a condition against: the stored item
// when present, otherwise nil (evalCondition treats nil as an empty item).
func condExisting(item map[string]any, present bool) map[string]any {
	if !present {
		return nil
	}

	return item
}

// oldImage returns a defensive copy of the stored item for return to the caller
// (ReturnValues=ALL_OLD / the conflicting item on a failed condition), or nil
// when there was no stored item.
func oldImage(item map[string]any, present bool) map[string]any {
	if !present {
		return nil
	}

	return maps.Clone(item)
}

// checkConditionLocked evaluates cond against the current stored item, returning
// driver.ReasonConditionalCheckFailed (carrying the conflicting item) on a failed
// condition, the parse error on a malformed expression, or nil when it passes.
// Caller must hold m.mu.
func checkConditionLocked(cond driver.Condition, item map[string]any, present bool) error {
	ok, err := evalCondition(cond, condExisting(item, present))
	if err != nil {
		return err
	}

	if !ok {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonConditionalCheckFailed, "The conditional request failed").
			WithDetails(driver.ReturnedItem{Item: oldImage(item, present)})
	}

	return nil
}

// emitWriteMetrics pushes the per-write CloudWatch metrics shared by every
// mutating operation: ConsumedWriteCapacityUnits on {TableName} and the
// SuccessfulRequestLatency of op on {TableName, Operation}.
func (m *Mock) emitWriteMetrics(ctx context.Context, table, op string, start time.Time) {
	m.emitMetric(ctx, "ConsumedWriteCapacityUnits", 1, unitCount, map[string]string{dimTableName: table})
	m.emitRequestLatency(ctx, table, op, start)
}

// PutItemConditional writes item only if cond passes, evaluating the condition
// and the write atomically under m.mu. It returns the previous stored item (nil
// if none) for ReturnValues=ALL_OLD, or driver.ReasonConditionalCheckFailed when the
// condition fails.
func (m *Mock) PutItemConditional(
	ctx context.Context, table string, item map[string]any, cond driver.Condition,
) (map[string]any, error) {
	start := m.opts.Clock.Now()

	cond, err := prepareCondition(cond)
	if err != nil {
		return nil, err
	}

	var changes streamBatch

	m.mu.Lock()

	td, exists := m.tables[table]
	if !exists {
		m.mu.Unlock()
		return nil, cerrors.Newf(cerrors.NotFound, "table %s not found", table)
	}

	stored, err := preparePut(&td.config, item)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}

	key := itemKey(td.config, stored)
	oldItem, hadOld := td.items.Get(key)

	if err := checkConditionLocked(cond, oldItem, hadOld); err != nil {
		m.mu.Unlock()
		return nil, err
	}

	td.items.Set(key, stored)
	m.recordStreamEvent(&changes, td, oldItem, stored, hadOld)
	m.mu.Unlock()
	m.deliverStreams(ctx, changes)

	m.emitWriteMetrics(ctx, table, opPutItem, start)

	return oldImage(oldItem, hadOld), nil
}

// DeleteItemConditional deletes the item at key only if cond passes, evaluating
// the condition and the delete atomically under m.mu. It returns the deleted
// item (nil if none) for ReturnValues=ALL_OLD, or driver.ReasonConditionalCheckFailed
// when the condition fails.
func (m *Mock) DeleteItemConditional(
	ctx context.Context, table string, key map[string]any, cond driver.Condition,
) (map[string]any, error) {
	start := m.opts.Clock.Now()

	cond, err := prepareCondition(cond)
	if err != nil {
		return nil, err
	}

	var changes streamBatch

	m.mu.Lock()

	td, exists := m.tables[table]
	if !exists {
		m.mu.Unlock()
		return nil, cerrors.Newf(cerrors.NotFound, "table %s not found", table)
	}

	if err := validateKeySchema(td.config, key); err != nil {
		m.mu.Unlock()
		return nil, err
	}

	k := itemKey(td.config, key)
	oldItem, hadOld := td.items.Get(k)

	if err := checkConditionLocked(cond, oldItem, hadOld); err != nil {
		m.mu.Unlock()
		return nil, err
	}

	td.items.Delete(k)

	if hadOld {
		m.recordStreamRemove(&changes, td, oldItem)
	}

	m.mu.Unlock()
	m.deliverStreams(ctx, changes)

	m.emitWriteMetrics(ctx, table, opDeleteItem, start)

	return oldImage(oldItem, hadOld), nil
}

// UpdateItemConditional applies input's update only if cond passes, evaluating
// the condition and the update atomically under m.mu (upserting a missing item
// exactly like UpdateItem). It returns the post-update item and the pre-update
// image (nil when the item was created), or driver.ReasonConditionalCheckFailed when
// the condition fails.
//
//nolint:gocritic // hugeParam: input mirrors the driver's UpdateItem signature.
func (m *Mock) UpdateItemConditional(
	ctx context.Context, input driver.UpdateItemInput, cond driver.Condition,
) (updated, old map[string]any, err error) {
	start := m.opts.Clock.Now()

	if err = expressAttributeUpdates(&input, &cond); err != nil {
		return nil, nil, err
	}

	if cond, err = prepareCondition(cond); err != nil {
		return nil, nil, err
	}

	var changes streamBatch

	m.mu.Lock()

	td, exists := m.tables[input.Table]
	if !exists {
		m.mu.Unlock()
		return nil, nil, cerrors.Newf(cerrors.NotFound, "table %s not found", input.Table)
	}

	input, perr := prepareUpdate(td.config, input)
	if perr != nil {
		m.mu.Unlock()
		return nil, nil, perr
	}

	k := itemKey(td.config, input.Key)
	item, ok := td.items.Get(k)

	if cerr := checkConditionLocked(cond, item, ok); cerr != nil {
		m.mu.Unlock()
		return nil, nil, cerr
	}

	base, oldItem := updateBaseImage(item, ok, input.Key)

	result, aerr := driver.ApplyUpdate(base, input)
	if aerr != nil {
		m.mu.Unlock()
		return nil, nil, aerr
	}

	if verr := validateUpdateResult(result); verr != nil {
		m.mu.Unlock()
		return nil, nil, verr
	}

	td.items.Set(k, result)
	m.recordStreamEvent(&changes, td, oldItem, result, true)
	m.mu.Unlock()
	m.deliverStreams(ctx, changes)

	m.emitWriteMetrics(ctx, input.Table, opUpdateItem, start)

	return maps.Clone(result), oldItem, nil
}

// updateBaseImage resolves the base item an UpdateExpression mutates and the
// pre-update image reported for ALL_OLD/UPDATED_OLD. A present item seeds both; a
// missing item upserts from the key attributes with no pre-image.
func updateBaseImage(item map[string]any, present bool, key map[string]any) (base, old map[string]any) {
	if present {
		return copyItem(item), copyItem(item)
	}

	return copyItem(key), nil
}

// TransactWrite executes an atomic TransactWriteItems: every ConditionExpression
// is evaluated, and only if all pass are all writes applied. The whole set runs
// under a single hold of m.mu, so the transaction is all-or-nothing and isolated
// from concurrent single-item writes. On any failed condition it returns a
// driver.ReasonTransactionCanceled naming the failed operations and writes nothing.
func (m *Mock) TransactWrite(ctx context.Context, ops []driver.TransactOp, clientRequestToken string) error {
	start := m.opts.Clock.Now()

	if err := m.checkTransactItems(ops); err != nil {
		return err
	}

	ops, err := prepareTransactOps(ops)
	if err != nil {
		return err
	}

	changes, committed, err := m.transactWriteLocked(ops, clientRequestToken)
	if err != nil {
		return err
	}

	m.deliverStreams(ctx, changes)

	// Metrics are published after m.mu is released. A committed transaction
	// consumes 2 write capacity units per item, as real DynamoDB transactions do;
	// an idempotent replay is a successful request that writes nothing.
	for _, table := range transactTables(ops) {
		if committed {
			m.emitMetric(ctx, "ConsumedWriteCapacityUnits", transactWCUPerItem*float64(transactItemCount(ops, table)),
				unitCount, map[string]string{dimTableName: table})
		}

		m.emitRequestLatency(ctx, table, opTransactWriteItems, start)
	}

	return nil
}

const maxTransactItems = 100

// checkTransactItems refuses a transaction that is too long or has two
// operations on one item.
func (m *Mock) checkTransactItems(ops []driver.TransactOp) error {
	if len(ops) > maxTransactItems {
		return cerrors.Newf(cerrors.InvalidArgument, "1 validation error detected: Value at 'transactItems' "+
			"failed to satisfy constraint: Member must have length less than or equal to %d", maxTransactItems)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	type target struct{ table, partition, sort string }

	seen := make(map[target]struct{}, len(ops))

	for i := range ops {
		td, ok := m.tables[ops[i].Table]
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "table %s not found", ops[i].Table)
		}

		key := opKeySource(&ops[i])
		id := target{table: ops[i].Table, partition: expr.CanonicalKey(key[td.config.PartitionKey])}

		if td.config.SortKey != "" {
			id.sort = expr.CanonicalKey(key[td.config.SortKey])
		}

		if _, dup := seen[id]; dup {
			return cerrors.New(cerrors.InvalidArgument, "Transaction request cannot include multiple operations on one item")
		}

		seen[id] = struct{}{}
	}

	return nil
}

// transactWCUPerItem is the write capacity a transactional write consumes per
// item (twice a standard write).
const transactWCUPerItem = 2

// transactTables returns the distinct tables of ops in first-seen order.
func transactTables(ops []driver.TransactOp) []string {
	var tables []string

	seen := map[string]struct{}{}

	for i := range ops {
		if _, ok := seen[ops[i].Table]; ok {
			continue
		}

		tables = append(tables, ops[i].Table)
		seen[ops[i].Table] = struct{}{}
	}

	return tables
}

func transactItemCount(ops []driver.TransactOp, table string) int {
	n := 0

	for i := range ops {
		if ops[i].Table == table {
			n++
		}
	}

	return n
}

// transactWriteLocked runs the transaction under m.mu. committed reports whether
// writes were applied (false for an idempotent replay); the caller delivers their
// change records after the unlock.
func (m *Mock) transactWriteLocked(
	ops []driver.TransactOp, clientRequestToken string,
) (changes streamBatch, committed bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if done, terr := m.checkTransactToken(clientRequestToken, ops); done {
		return nil, false, terr
	}

	tds, err := m.resolveTransactTables(ops)
	if err != nil {
		return nil, false, err
	}

	failed, err := evalTransactConditions(tds, ops)
	if err != nil {
		return nil, false, err
	}

	if len(failed) > 0 {
		return nil, false, cerrors.NewReason(cerrors.FailedPrecondition, driver.ReasonTransactionCanceled,
			"transaction canceled: one or more condition checks failed").WithDetails(driver.CancellationReasons{FailedConditions: failed})
	}

	plans, err := planTransactMutations(tds, ops)
	if err != nil {
		return nil, false, err
	}

	m.commitTransactMutations(&changes, plans)
	m.rememberTransactToken(clientRequestToken, ops)

	return changes, true, nil
}

// checkTransactToken applies TransactWriteItems idempotency. A replay carrying a
// ClientRequestToken still inside the window short-circuits: done=true with a
// nil error returns the cached success without re-applying when the request body
// matches, or ReasonIdempotentParameterMismatch when the same token carries a
// different body. done=false means apply the transaction normally. Caller holds
// m.mu.
func (m *Mock) checkTransactToken(token string, ops []driver.TransactOp) (done bool, err error) {
	if token == "" {
		return false, nil
	}

	m.pruneTransactTokens()

	rec, ok := m.txIdempotency[token]
	if !ok {
		return false, nil
	}

	if rec.fingerprint != transactFingerprint(ops) {
		return true, cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonIdempotentParameterMismatch,
			"Request parameters do not match the parameters of a previous call with the same client request token")
	}

	return true, nil
}

// rememberTransactToken records a committed transaction's token and fingerprint
// so a later retry is recognized as a replay. A no-op for an empty token. Caller
// holds m.mu.
func (m *Mock) rememberTransactToken(token string, ops []driver.TransactOp) {
	if token == "" {
		return
	}

	m.txIdempotency[token] = txIdempotencyRecord{
		fingerprint: transactFingerprint(ops),
		storedAt:    m.opts.Clock.Now(),
	}
}

// pruneTransactTokens drops tokens older than the idempotency window so the map
// does not grow without bound. Caller holds m.mu.
func (m *Mock) pruneTransactTokens() {
	now := m.opts.Clock.Now()
	for tok, rec := range m.txIdempotency {
		if now.Sub(rec.storedAt) > transactIdempotencyWindow {
			delete(m.txIdempotency, tok)
		}
	}
}

// transactFingerprint is a stable digest of a transaction's operations, letting
// a ClientRequestToken replay tell an identical request (idempotent no-op) from
// a different one (parameter mismatch). json.Marshal sorts map keys, so the
// digest is deterministic across replays.
func transactFingerprint(ops []driver.TransactOp) string {
	b, err := json.Marshal(ops)
	if err != nil {
		return ""
	}

	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])
}

// resolveTransactTables resolves and structurally validates every operation's
// target before any condition is evaluated or any write applied. A missing table
// is a ResourceNotFound (not a cancellation), matching real DynamoDB. Caller must
// hold m.mu.
func (m *Mock) resolveTransactTables(ops []driver.TransactOp) ([]*tableData, error) {
	tds := make([]*tableData, len(ops))

	for i := range ops {
		td, exists := m.tables[ops[i].Table]
		if !exists {
			return nil, cerrors.Newf(cerrors.NotFound, "table %s not found", ops[i].Table)
		}

		if err := validateTransactOp(td, &ops[i]); err != nil {
			return nil, err
		}

		tds[i] = td
	}

	return tds, nil
}

// validateTransactOp enforces the per-operation structural rules (a Put carries a
// valid, sized item; the keyed operations carry a non-empty key) before the
// transaction commits anything.
func validateTransactOp(td *tableData, op *driver.TransactOp) error {
	if op.Kind == driver.TransactPut {
		if err := validateItemKeys(td.config, op.Item); err != nil {
			return err
		}

		return validateItemSize(op.Item)
	}

	if op.Kind == driver.TransactUpdate {
		_, err := prepareUpdate(td.config, transactUpdateInput(op))
		return err
	}

	return validateKeySchema(td.config, op.Key)
}

func transactUpdateInput(op *driver.TransactOp) driver.UpdateItemInput {
	return driver.UpdateItemInput{
		Table:            op.Table,
		Key:              op.Key,
		UpdateExpression: op.UpdateExpression,
		ExprNames:        op.ExprNames,
		ExprValues:       op.ExprValues,
	}
}

// validateUpdateResult checks the item an update produced before it is stored.
func validateUpdateResult(result map[string]any) error {
	if err := checkArithmetic(result); err != nil {
		return err
	}

	return validateItemSize(result)
}

// opKeySource returns the attributes that identify an operation's target item:
// the full item for a Put, the Key for the others.
func opKeySource(op *driver.TransactOp) map[string]any {
	if op.Kind == driver.TransactPut {
		return op.Item
	}

	return op.Key
}

// evalTransactConditions evaluates every operation's ConditionExpression against
// current state, returning the indices (request order) whose condition failed. A
// malformed expression surfaces as a non-nil error. Caller must hold m.mu.
func evalTransactConditions(tds []*tableData, ops []driver.TransactOp) ([]int, error) {
	var failed []int

	for i := range ops {
		td := tds[i]
		cur, had := td.items.Get(itemKey(td.config, opKeySource(&ops[i])))

		ok, err := evalCondition(ops[i].Condition, condExisting(cur, had))
		if err != nil {
			return nil, err
		}

		if !ok {
			failed = append(failed, i)
		}
	}

	return failed, nil
}

// txMutation is one planned, condition-passed transaction write, computed before
// anything is committed so a compute error (e.g. an oversized update) aborts the
// whole transaction with nothing written.
type txMutation struct {
	td       *tableData
	key      string
	newItem  map[string]any
	oldItem  map[string]any
	hadOld   bool
	isDelete bool
	isNoop   bool // ConditionCheck: asserts a condition, writes nothing
}

// planTransactMutations computes the resulting write for every operation without
// applying any, so a compute/validation error leaves the store untouched. Caller
// must hold m.mu.
func planTransactMutations(tds []*tableData, ops []driver.TransactOp) ([]txMutation, error) {
	plans := make([]txMutation, len(ops))

	for i := range ops {
		plan, err := planTransactOp(tds[i], &ops[i])
		if err != nil {
			return nil, err
		}

		plans[i] = plan
	}

	return plans, nil
}

// planTransactOp computes a single operation's write against current state.
func planTransactOp(td *tableData, op *driver.TransactOp) (txMutation, error) {
	switch op.Kind {
	case driver.TransactPut:
		key := itemKey(td.config, op.Item)
		old, had := td.items.Get(key)

		return txMutation{td: td, key: key, newItem: maps.Clone(op.Item), oldItem: old, hadOld: had}, nil
	case driver.TransactDelete:
		key := itemKey(td.config, op.Key)
		old, had := td.items.Get(key)

		return txMutation{td: td, key: key, oldItem: old, hadOld: had, isDelete: true}, nil
	case driver.TransactUpdate:
		return planTransactUpdate(td, op)
	default: // ConditionCheck
		return txMutation{isNoop: true}, nil
	}
}

// planTransactUpdate runs the UpdateExpression against the current (or upserted)
// item, validating the result size, and returns the staged write.
func planTransactUpdate(td *tableData, op *driver.TransactOp) (txMutation, error) {
	key := itemKey(td.config, op.Key)
	item, ok := td.items.Get(key)
	base, oldItem := updateBaseImage(item, ok, op.Key)

	result, err := driver.ApplyUpdate(base, transactUpdateInput(op))
	if err != nil {
		return txMutation{}, err
	}

	if err := validateUpdateResult(result); err != nil {
		return txMutation{}, err
	}

	return txMutation{td: td, key: key, newItem: result, oldItem: oldItem, hadOld: true}, nil
}

// commitTransactMutations applies every staged write and records its stream
// event. Conditions and computes have already succeeded, so this cannot fail.
// Caller must hold m.mu.
func (m *Mock) commitTransactMutations(changes *streamBatch, plans []txMutation) {
	for i := range plans {
		p := plans[i]

		switch {
		case p.isNoop:
			continue
		case p.isDelete:
			p.td.items.Delete(p.key)

			if p.hadOld {
				m.recordStreamRemove(changes, p.td, p.oldItem)
			}
		default:
			p.td.items.Set(p.key, p.newItem)
			m.recordStreamEvent(changes, p.td, p.oldItem, p.newItem, p.hadOld)
		}
	}
}
