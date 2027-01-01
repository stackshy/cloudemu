// Package driver defines the interface for database service implementations.
package driver

import (
	"context"
	"fmt"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

// TTLConfig configures TTL for a table.
type TTLConfig struct {
	Enabled       bool
	AttributeName string // the field containing the TTL timestamp
}

// StreamRecord represents a change event in a stream.
type StreamRecord struct {
	EventID        string
	EventType      string // "INSERT", "MODIFY", "REMOVE"
	Table          string
	Keys           map[string]any
	NewImage       map[string]any
	OldImage       map[string]any
	Timestamp      time.Time
	SequenceNumber string
}

// StreamConfig configures streams for a table.
type StreamConfig struct {
	Enabled  bool
	ViewType string // "NEW_IMAGE", "OLD_IMAGE", "NEW_AND_OLD_IMAGES", "KEYS_ONLY"
}

// StreamIterator allows reading stream records.
type StreamIterator struct {
	ShardID   string
	Records   []StreamRecord
	NextToken string
}

// TableConfig describes a table to create.
type TableConfig struct {
	Name         string
	PartitionKey string
	SortKey      string
	GSIs         []GSIConfig
	// LSIs carries the Local Secondary Indexes declared at create time. Like
	// GSIs they share the table's partition key but define an alternate sort
	// key; a describe echoes them so an IaC-declared LSI round-trips.
	LSIs []LSIConfig
	// Attributes carries the attribute definitions (name + type) so a describe
	// echoes them back; an IaC client compares them and otherwise sees a diff.
	Attributes []AttributeDef
	// BillingMode is "PROVISIONED" (default) or "PAY_PER_REQUEST".
	BillingMode string
	// ReadCapacityUnits/WriteCapacityUnits carry the provisioned throughput so a
	// describe echoes them back; a PROVISIONED table otherwise reads 0/0 and an
	// IaC client sees a perpetual diff. Ignored for PAY_PER_REQUEST.
	ReadCapacityUnits  int64
	WriteCapacityUnits int64
	// StreamEnabled/StreamViewType carry the requested StreamSpecification. When
	// StreamEnabled is set the provider turns on the change stream and populates
	// StreamArn/StreamLabel, which a describe surfaces as LatestStreamArn/Label.
	StreamEnabled  bool
	StreamViewType string
	StreamArn      string
	StreamLabel    string
	// DeletionProtectionEnabled carries the deletion-protection toggle. A
	// describe echoes it back (default false); once on, DeleteTable is rejected.
	// An IaC client that sets it otherwise reads back nothing and sees a
	// perpetual diff.
	DeletionProtectionEnabled bool
	// TableClass is "STANDARD" (default) or "STANDARD_INFREQUENT_ACCESS". A
	// describe echoes it back as TableClassSummary; an IaC client that sets it
	// otherwise sees a perpetual diff.
	TableClass string
	// TableArn, CreatedAtUnix and TableID are populated by the provider on
	// create. TableID is a UUID a real table carries and IaC clients read back.
	TableArn      string
	CreatedAtUnix float64
	TableID       string
}

// HasGSI reports whether the table declares a Global Secondary Index named name.
func (c *TableConfig) HasGSI(name string) bool {
	for i := range c.GSIs {
		if c.GSIs[i].Name == name {
			return true
		}
	}

	return false
}

// AttributeDef is a DynamoDB attribute definition (name + scalar type S/N/B).
type AttributeDef struct {
	Name string
	Type string
}

// GSIConfig describes a Global Secondary Index.
type GSIConfig struct {
	Name         string
	PartitionKey string
	SortKey      string
	// Projection is the DynamoDB projection type (ALL, KEYS_ONLY, INCLUDE); a
	// describe echoes it so an IaC client's declared index round-trips.
	Projection string
	// NonKeyAttributes are the base-table attributes an INCLUDE projection copies
	// into the index in addition to the key attributes. Ignored for ALL/KEYS_ONLY.
	NonKeyAttributes []string
}

// LSIConfig describes a Local Secondary Index. An LSI shares the table's
// partition key and defines an alternate sort key. Projection is the DynamoDB
// projection type (ALL, KEYS_ONLY, INCLUDE), echoed by a describe.
type LSIConfig struct {
	Name       string
	SortKey    string
	Projection string
	// NonKeyAttributes are the base-table attributes an INCLUDE projection copies
	// into the index in addition to the key attributes. Ignored for ALL/KEYS_ONLY.
	NonKeyAttributes []string
}

// UpdateAction represents a single field-level update action. It is the legacy,
// pre-expression update form; the wire handler uses UpdateExpression instead.
type UpdateAction struct {
	Action string // "SET" or "REMOVE"
	Field  string
	Value  any // ignored for REMOVE
}

// UpdateItemInput describes an update operation on an existing item. When
// UpdateExpression is set it takes precedence and is evaluated with full
// DynamoDB grammar (SET arithmetic, if_not_exists, list_append, ADD, DELETE);
// otherwise the legacy Actions are applied. ExprNames/ExprValues resolve the
// expression's #aliases and :placeholders.
type UpdateItemInput struct {
	Table            string
	Key              map[string]any
	Actions          []UpdateAction
	UpdateExpression string
	ExprNames        map[string]string
	ExprValues       map[string]any
	// AttributeUpdates is DynamoDB's legacy way to state an update by attribute
	// name. A request has either this or an UpdateExpression.
	AttributeUpdates map[string]AttributeUpdate
}

// ApplyUpdate applies input's update to a caller-owned copy of item, mutating
// it in place and returning it. It runs the full UpdateExpression grammar when
// input.UpdateExpression is set, otherwise the legacy SET/REMOVE Actions. It is
// shared by every database provider so update semantics stay identical across
// clouds.
//
//nolint:gocritic // hugeParam: input mirrors the driver's UpdateItem signature.
func ApplyUpdate(item map[string]any, input UpdateItemInput) (map[string]any, error) {
	if input.UpdateExpression != "" {
		prog, err := expr.ParseUpdate(input.UpdateExpression, input.ExprNames, input.ExprValues)
		if err != nil {
			return nil, err
		}

		return expr.ApplyUpdate(item, prog)
	}

	for _, action := range input.Actions {
		switch action.Action {
		case "SET":
			item[action.Field] = action.Value
		case "REMOVE":
			delete(item, action.Field)
		default:
			return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported action: %s", action.Action)
		}
	}

	return item, nil
}

// KeyCondition defines a key condition for queries.
type KeyCondition struct {
	PartitionKey string
	PartitionVal any
	SortOp       string // "=", "<", ">", "<=", ">=", "BETWEEN", "BEGINS_WITH"
	SortVal      any
	SortValEnd   any // for BETWEEN
}

// ScanFilter defines a scan filter.
type ScanFilter struct {
	Field string
	Op    string // "=", "!=", "<", ">", "<=", ">=", "CONTAINS", "BEGINS_WITH"
	Value any
}

// QueryInput configures a query operation.
type QueryInput struct {
	Table        string
	IndexName    string
	KeyCondition KeyCondition
	// Filters is the legacy pre-simplified post-key-condition filter, applied
	// to items that already match the key condition (same semantics as
	// Scan.Filters). Retained for back-compat; ignored when FilterExpression
	// is set.
	Filters []ScanFilter

	// FilterExpression is the raw DynamoDB FilterExpression. When non-empty it
	// is parsed and evaluated with full grammar fidelity (functions, boolean
	// operators, IN/BETWEEN, type-aware comparisons), taking precedence over
	// the legacy Filters. ExprNames/ExprValues resolve #alias and :placeholder
	// tokens (values already decoded to native Go).
	FilterExpression string
	ExprNames        map[string]string
	ExprValues       map[string]any

	Limit     int
	PageToken string

	// ExclusiveStartKey selects key-based continuation (DynamoDB-style):
	// the page starts after the item with these key attributes. Mutually
	// exclusive with PageToken.
	ExclusiveStartKey map[string]any

	// SortDescending reverses the stable key ordering before paging.
	// The zero value (ascending) matches the historical behavior.
	SortDescending bool

	// ProjectionRequested reports that the caller supplied a ProjectionExpression
	// which the wire layer will apply to the returned items. It only matters for
	// a Local Secondary Index: real DynamoDB transparently fetches non-projected
	// attributes from the base table, so when a projection is requested the driver
	// must expose the full base item (letting the wire layer select any
	// attribute). With no projection an index query defaults to
	// ALL_PROJECTED_ATTRIBUTES, so the driver still trims to the projected set.
	ProjectionRequested bool

	// Select is the DynamoDB Select mode, any mode when empty. The caller
	// shapes the items by it.
	Select string
}

// ScanInput configures a scan operation.
type ScanInput struct {
	Table string
	// IndexName scans a secondary index instead of the base table. Items lacking
	// the index's key attributes are skipped (sparse index), and only the
	// index's projected attributes are returned.
	IndexName string
	// Filters is the legacy pre-simplified filter; ignored when
	// FilterExpression is set. Retained for back-compat.
	Filters []ScanFilter

	// FilterExpression is the raw DynamoDB FilterExpression, evaluated with
	// full grammar fidelity when non-empty (see QueryInput.FilterExpression).
	FilterExpression string
	ExprNames        map[string]string
	ExprValues       map[string]any

	Limit     int
	PageToken string

	// ExclusiveStartKey selects key-based continuation; see QueryInput.
	ExclusiveStartKey map[string]any

	// ProjectionRequested reports that the caller supplied a ProjectionExpression;
	// see QueryInput.ProjectionRequested. On a Local Secondary Index scan it makes
	// the driver expose the full base item so non-projected attributes can be
	// fetched, matching real DynamoDB.
	ProjectionRequested bool

	// Select is the DynamoDB Select mode; see QueryInput.Select.
	Select string

	// Segment/TotalSegments select one shard of a parallel scan. When
	// TotalSegments is non-nil the scan returns only the items whose stable
	// primary-key hash falls in Segment, so the union of all TotalSegments shards
	// covers every item exactly once (no duplicate, no skip). Both nil is an
	// ordinary full scan. The AWS wire layer validates the pair before calling.
	Segment       *int32
	TotalSegments *int32
}

// QueryResult is the result of a query or scan.
type QueryResult struct {
	Items         []map[string]any
	Count         int
	NextPageToken string

	// ScannedCount is the number of items examined before a FilterExpression
	// was applied (items matching the key condition for Query, all items for
	// Scan). Count is the post-filter count; the two differ when a filter drops
	// items, exactly as real DynamoDB reports.
	ScannedCount int

	// LastEvaluatedKey holds the key attributes of the last returned item
	// whenever more items remain, enabling DynamoDB-style continuation.
	LastEvaluatedKey map[string]any
}

// IndexInfo describes a Global Secondary Index.
type IndexInfo struct {
	Name         string
	PartitionKey string
	SortKey      string
	Status       string // "ACTIVE", "CREATING", "DELETING"
}

// AccountLocation is one region entry in a Cosmos account's declared
// topology, mirroring the ARM `Location` shape (locationName +
// failoverPriority + isZoneRedundant) without depending on any ARM wire type.
type AccountLocation struct {
	Name             string // region name, e.g. "westus2"
	FailoverPriority int32  // 0 = write region; must be unique per account
	IsZoneRedundant  bool
}

// AccountAttributes are the Cosmos-DB-account cost/identity attributes a real
// Azure `documentdb/databaseaccounts` resource carries but a DynamoDB/Firestore
// table does not. Surfaced through the optional TableAttributes capability.
type AccountAttributes struct {
	Kind           string            // GlobalDocumentDB / MongoDB
	OfferType      string            // databaseAccountOfferType (Standard)
	EnableFreeTier bool              // free-tier flag (cost)
	Capabilities   []string          // e.g. EnableServerless (cost)
	Location       string            // creation region (e.g. eastus), first/write location
	ResourceGroup  string            // owning resource group (for byRG listing)
	Subscription   string            // owning subscription; account names are global across subscriptions
	Tags           map[string]string // user-supplied resource tags
	// Locations is the full multi-region topology declared at create time (or
	// last reordered by failoverPriorityChange). Locations/readLocations/
	// writeLocations/failoverPolicies are all derived from this one list.
	// Empty means the account is single-region, using Location above.
	Locations []AccountLocation
	// EnableMultipleWriteLocations mirrors the ARM property of the same name:
	// when true every declared location accepts writes, not just priority 0.
	EnableMultipleWriteLocations bool
	// EnableAutomaticFailover mirrors the ARM property of the same name: when
	// true a single-write-region account fails over automatically to the next
	// priority region. Default false.
	EnableAutomaticFailover bool
	// DisableKeyBasedMetadataWriteAccess mirrors the ARM property of the same
	// name: when true, account keys cannot change databases or containers.
	DisableKeyBasedMetadataWriteAccess bool
	// DisableLocalAuth mirrors the ARM property of the same name: when true,
	// the data plane takes Entra tokens only and refuses the account keys.
	DisableLocalAuth bool
	// PublicNetworkAccess mirrors the ARM property of the same name (Enabled /
	// Disabled). Empty means the account uses Azure's Enabled default.
	PublicNetworkAccess string
	// ConsistencyPolicy is the account's default consistency level (and, for
	// BoundedStaleness, its staleness bounds). Empty DefaultConsistencyLevel
	// means the account uses Cosmos's Session default.
	ConsistencyPolicy ConsistencyPolicy
	// BackupPolicy is the account's backup mode and its settings. Empty Type
	// means the account uses Azure's Periodic default.
	BackupPolicy BackupPolicy
	// MinimalTLSVersion mirrors the ARM `minimalTlsVersion` property (Tls /
	// Tls11 / Tls12). Empty means the account uses Azure's Tls12 default.
	MinimalTLSVersion string
	// KeyVersions counts how often each account key (primary, secondary,
	// primaryReadonly, secondaryReadonly) was regenerated, so a regenerated key
	// differs from the one it replaced. Absent means never regenerated.
	KeyVersions map[string]int
}

// ConsistencyPolicy mirrors the ARM Cosmos `consistencyPolicy` shape: the
// account's default consistency level, plus the staleness bounds that apply
// only when the level is BoundedStaleness.
type ConsistencyPolicy struct {
	DefaultConsistencyLevel string // Session (default) / Strong / BoundedStaleness / Eventual / ConsistentPrefix
	MaxIntervalInSeconds    int32  // BoundedStaleness only
	MaxStalenessPrefix      int64  // BoundedStaleness only
}

// BackupPolicy mirrors the ARM Cosmos `backupPolicy` shape: the backup mode
// (Periodic or Continuous) plus the settings of that mode. The periodic fields
// apply only to Periodic, ContinuousTier only to Continuous.
type BackupPolicy struct {
	Type                           string // Periodic (default) / Continuous
	BackupIntervalInMinutes        int32  // Periodic only
	BackupRetentionIntervalInHours int32  // Periodic only
	BackupStorageRedundancy        string // Periodic only: Geo / Local / Zone
	ContinuousTier                 string // Continuous only: Continuous7Days / Continuous30Days
}

// TableAttributes is an OPTIONAL capability, discovered by type assertion (like
// the storage BucketAttributes capability): a provider whose tables map to a
// richer account resource (Azure Cosmos DB) exposes the account's cost
// attributes. DynamoDB/Firestore don't implement it and contribute nothing.
type TableAttributes interface {
	TableAttributes(ctx context.Context, table string) (AccountAttributes, error)
}

// Database is the interface that database provider implementations must satisfy.
//
//cloudemu:primary
type Database interface {
	CreateTable(ctx context.Context, config TableConfig) error
	DeleteTable(ctx context.Context, name string) error
	DescribeTable(ctx context.Context, name string) (*TableConfig, error)
	ListTables(ctx context.Context) ([]string, error)

	PutItem(ctx context.Context, table string, item map[string]any) error
	GetItem(ctx context.Context, table string, key map[string]any) (map[string]any, error)
	UpdateItem(ctx context.Context, input UpdateItemInput) (map[string]any, error)
	DeleteItem(ctx context.Context, table string, key map[string]any) error
	Query(ctx context.Context, input QueryInput) (*QueryResult, error)
	Scan(ctx context.Context, input ScanInput) (*QueryResult, error)

	BatchPutItems(ctx context.Context, table string, items []map[string]any) error
	BatchGetItems(ctx context.Context, table string, keys []map[string]any) ([]map[string]any, error)

	// TTL
	UpdateTTL(ctx context.Context, table string, config TTLConfig) error
	DescribeTTL(ctx context.Context, table string) (*TTLConfig, error)

	// Streams / Change Feed
	UpdateStreamConfig(ctx context.Context, table string, config StreamConfig) error
	GetStreamRecords(ctx context.Context, table string, limit int, token string) (*StreamIterator, error)

	// Transactional writes
	TransactWriteItems(ctx context.Context, table string, puts []map[string]any, deletes []map[string]any) error

	// Global Secondary Indexes
	CreateIndex(ctx context.Context, table string, config GSIConfig) (*IndexInfo, error)
	DeleteIndex(ctx context.Context, table, indexName string) error
	DescribeIndex(ctx context.Context, table, indexName string) (*IndexInfo, error)
	ListIndexes(ctx context.Context, table string) ([]IndexInfo, error)

	// Tagging
	TagResource(ctx context.Context, table string, tags map[string]string) error
	UntagResource(ctx context.Context, table string, tagKeys []string) error
	ListTagsOfResource(ctx context.Context, table string) (map[string]string, error)
}

// CompareValues orders two attribute values the way the real services do:
// numbers numerically, strings lexically, bools false<true. Mixed types
// order by a fixed type rank so the ordering stays total and deterministic
// (numbers < strings < bools < everything else).
func CompareValues(a, b any) int {
	an, aIsNum := toFloat(a)
	bn, bIsNum := toFloat(b)

	switch {
	case aIsNum && bIsNum:
		switch {
		case an < bn:
			return -1
		case an > bn:
			return 1
		}
		return 0
	case aIsNum:
		return -1
	case bIsNum:
		return 1
	}

	as, aIsStr := a.(string)
	bs, bIsStr := b.(string)

	switch {
	case aIsStr && bIsStr:
		return strings.Compare(as, bs)
	case aIsStr:
		return -1
	case bIsStr:
		return 1
	}

	ab, aIsBool := a.(bool)
	bb, bIsBool := b.(bool)

	switch {
	case aIsBool && bIsBool:
		switch {
		case !ab && bb:
			return -1
		case ab && !bb:
			return 1
		}
		return 0
	case aIsBool:
		return -1
	case bIsBool:
		return 1
	}

	return strings.Compare(fmt.Sprintf("%v", a), fmt.Sprintf("%v", b))
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case expr.Number:
		return n.Float()
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	}
	return 0, false
}

// KeyAttributes extracts the named fields from an item: the shape handed
// back as LastEvaluatedKey. Empty field names are skipped.
func KeyAttributes(item map[string]any, fields ...string) map[string]any {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		if f == "" {
			continue
		}
		if v, ok := item[f]; ok {
			out[f] = v
		}
	}
	return out
}
