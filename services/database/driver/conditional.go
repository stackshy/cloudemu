package driver

import "context"

// This file defines the shared types for ATOMIC conditional writes and
// transactions. A DynamoDB ConditionExpression must be evaluated and the write
// applied under a single hold of the provider's table lock; evaluating it in the
// wire layer with a separate GetItem (check) followed by a separate mutation
// (act) leaves a TOCTOU window in which two concurrent conditional writes on one
// key can both succeed. These types carry the raw condition down to the provider
// so the check and the write are one atomic step.
//
// They are consumed by the AWS DynamoDB wire handler and the AWS provider via an
// optional, type-asserted capability (like UpdateThroughput / SetPITR) and are
// deliberately kept off the cross-cloud Database interface.

// Condition is a DynamoDB ConditionExpression carried to the provider so it can
// parse (via expr.ParseCondition) and evaluate the condition against the current
// stored item while holding the table lock, making the check and the subsequent
// write atomic. An empty Expression is an unconditional write (always passes).
// Values are already decoded to native Go (expr.Number, []byte, nested maps),
// matching the stored item shape the evaluator compares against.
type Condition struct {
	Expression string
	Names      map[string]string
	Values     map[string]any
	// Expected is DynamoDB's legacy way to state a condition, joined by
	// ConditionalOperator ("AND" when empty). A request has either this or an
	// Expression.
	Expected            map[string]ExpectedAttribute
	ConditionalOperator string
}

// LegacyValue is an attribute value of a legacy DynamoDB write parameter. Set
// tells a NULL value from none.
type LegacyValue struct {
	Value any
	Set   bool
}

// ExpectedAttribute is one entry of DynamoDB's legacy Expected map. Values is
// the AttributeValueList, nil when the request has none.
type ExpectedAttribute struct {
	Value              LegacyValue
	Exists             *bool
	ComparisonOperator string
	Values             []any
}

// AttributeUpdate is one entry of UpdateItem's legacy AttributeUpdates map.
type AttributeUpdate struct {
	Action string
	Value  LegacyValue
}

// TransactOp kinds, mirroring the four DynamoDB TransactWriteItems actions.
const (
	TransactPut            = "Put"
	TransactDelete         = "Delete"
	TransactUpdate         = "Update"
	TransactConditionCheck = "ConditionCheck"
)

// TransactOp is one operation in an atomic TransactWriteItems. Kind selects the
// mutation. Condition (optional) is evaluated against the current item before
// ANY op is applied: all conditions are checked, then all writes applied, under
// a single lock hold, so the transaction is all-or-nothing. For a Put, Item
// carries the full item; for the others Key identifies the target and
// UpdateExpression/ExprNames/ExprValues drive an Update. A ConditionCheck asserts
// its Condition but writes nothing.
type TransactOp struct {
	Kind             string
	Table            string
	Item             map[string]any
	Key              map[string]any
	Condition        Condition
	UpdateExpression string
	ExprNames        map[string]string
	ExprValues       map[string]any
}

// Reasons of the DynamoDB conditional write errors.
const (
	// ReasonConditionalCheckFailed is a conditional write whose
	// ConditionExpression evaluated to false. Its detail is a ReturnedItem.
	ReasonConditionalCheckFailed = "ConditionalCheckFailed"
	// ReasonTransactionCanceled is an atomic transaction with a
	// ConditionExpression that evaluated to false; no write is applied. Its
	// detail is a CancellationReasons.
	ReasonTransactionCanceled = "TransactionCanceled"
	// ReasonIdempotentParameterMismatch is an atomic transaction replayed with a
	// ClientRequestToken that was already used within the idempotency window for
	// a different request body.
	ReasonIdempotentParameterMismatch = "IdempotentParameterMismatch"
)

// ReturnedItem carries the conflicting stored item (nil when the item was
// absent), so the wire layer can satisfy
// ReturnValuesOnConditionCheckFailure=ALL_OLD without a second, racy lookup.
type ReturnedItem struct {
	Item map[string]any
}

// CancellationReasons holds the indices (in request order) of the operations of
// a canceled transaction whose condition failed.
type CancellationReasons struct {
	FailedConditions []int
}

// ConditionalWriter is an OPTIONAL capability, discovered by type assertion:
// the atomic conditional writes and transactions of AWS DynamoDB. Each method
// checks its conditions and writes under one hold of the table lock. A failed
// condition is a ReasonConditionalCheckFailed (single write) or a
// ReasonTransactionCanceled (transaction).
type ConditionalWriter interface {
	PutItemConditional(ctx context.Context, table string, item map[string]any, cond Condition) (map[string]any, error)
	DeleteItemConditional(ctx context.Context, table string, key map[string]any, cond Condition) (map[string]any, error)
	UpdateItemConditional(
		ctx context.Context, input UpdateItemInput, cond Condition,
	) (updated, old map[string]any, err error)
	TransactWrite(ctx context.Context, ops []TransactOp, clientRequestToken string) error
	ValidateBatchWrite(ctx context.Context, table string, puts, deletes []map[string]any) error
}
