// Package dynamodb implements the DynamoDB JSON-RPC protocol as a
// server.Handler. Point the real aws-sdk-go-v2 DynamoDB client at a Server
// registered with this handler and operations work against an in-memory
// database driver.
package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/expr"
)

const targetPrefix = "DynamoDB_20120810."

// listTablesMaxPageSize is the maximum number of table names DynamoDB returns
// in a single ListTables page (also the default when Limit is unset).
const listTablesMaxPageSize = 100

const (
	keyTypeHash          = "HASH"
	keyTypeRange         = "RANGE"
	projectionAll        = "ALL"
	projectionInclude    = "INCLUDE"
	statusEnabled        = "ENABLED"
	statusDisabled       = "DISABLED"
	billingProvisioned   = "PROVISIONED"
	billingPayPerRequest = "PAY_PER_REQUEST"
	tableClassStandard   = "STANDARD"
)

// minProvisionedCapacity is the lowest ReadCapacityUnits/WriteCapacityUnits AWS
// accepts on a PROVISIONED table or index.
const minProvisionedCapacity = 1

// Default WarmThroughput units real DynamoDB reports on a table (and each GSI)
// created without an explicit warm-throughput setting. DescribeTable always
// carries a WarmThroughput block with a terminal Status; provider 6.x's
// waitTableActive polls it, so omitting it makes CreateTable hang forever.
const (
	defaultWarmReadUnitsPerSecond  = 12000
	defaultWarmWriteUnitsPerSecond = 4000
)

// warmThroughput builds the WarmThroughput wire block DescribeTable/CreateTable
// report for a table or a GSI. Status is always the terminal ACTIVE so a create
// or update waiter that gates on it completes.
func warmThroughput() map[string]any {
	return map[string]any{
		"ReadUnitsPerSecond":  defaultWarmReadUnitsPerSecond,
		"WriteUnitsPerSecond": defaultWarmWriteUnitsPerSecond,
		"Status":              "ACTIVE",
	}
}

// validateProvisionedThroughput enforces AWS's cross-field rule between an
// already-defaulted BillingMode and the ProvisionedThroughput that would result
// from applying a request: PROVISIONED requires both RCU and WCU to be at
// least 1, and PAY_PER_REQUEST forbids either being set. AWS rejects a
// violation with a ValidationException carrying the wording matched here.
func validateProvisionedThroughput(billingMode string, rcu, wcu int64) error {
	if billingMode == billingPayPerRequest {
		if rcu != 0 || wcu != 0 {
			return cerrors.New(cerrors.InvalidArgument,
				"One or more parameter values were invalid: "+
					"Neither ReadCapacityUnits nor WriteCapacityUnits can be specified when BillingMode is PAY_PER_REQUEST")
		}

		return nil
	}

	if rcu == 0 && wcu == 0 {
		return cerrors.New(cerrors.InvalidArgument,
			"One or more parameter values were invalid: "+
				"ProvisionedThroughput must be specified when BillingMode is not PAY_PER_REQUEST")
	}

	if rcu < minProvisionedCapacity {
		return cerrors.Newf(cerrors.InvalidArgument,
			"1 validation error detected: Value '%d' at 'provisionedThroughput.readCapacityUnits' "+
				"failed to satisfy constraint: Member must have value greater than or equal to 1", rcu)
	}

	if wcu < minProvisionedCapacity {
		return cerrors.Newf(cerrors.InvalidArgument,
			"1 validation error detected: Value '%d' at 'provisionedThroughput.writeCapacityUnits' "+
				"failed to satisfy constraint: Member must have value greater than or equal to 1", wcu)
	}

	return nil
}

// Query/Scan Select modes controlling which attributes (or only the counts) the
// result carries.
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
func validateSelect(sel, projectionExpr, indexName string) error {
	up := strings.ToUpper(sel)
	hasProj := projectionExpr != ""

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

// selectItems resolves the Items array a Query/Scan response carries for the
// given Select mode: Select=COUNT returns only the counts, so the Items array is
// emptied; every other mode returns the projected items unchanged.
func selectItems(sel string, items []map[string]any) []map[string]any {
	if strings.EqualFold(sel, selectCount) {
		return []map[string]any{}
	}

	return items
}

// projectionBlock builds the Projection wire block echoed by a describe. An
// INCLUDE projection also carries the NonKeyAttributes it copied so the
// declared index round-trips exactly.
func projectionBlock(projType string, nonKey []string) map[string]any {
	if projType == "" {
		projType = projectionAll
	}

	block := map[string]any{"ProjectionType": projType}
	if projType == projectionInclude && len(nonKey) > 0 {
		block["NonKeyAttributes"] = nonKey
	}

	return block
}

// conditionalWriter is the optional provider capability backing ATOMIC
// conditional writes and transactions. Discovered by type assertion (like
// throughputUpdater / pitrController) so it stays off the cross-cloud Database
// interface; only the AWS mock implements it. Each method evaluates the
// ConditionExpression(s) and applies the mutation under a single hold of the
// table lock, closing the check-then-act TOCTOU window a handler-level
// pre-check would leave open. A failed condition surfaces as a
// *dbdriver.ConditionalCheckFailed (single write) or *dbdriver.TransactionCanceled
// (transaction).
type conditionalWriter interface {
	PutItemConditional(ctx context.Context, table string, item map[string]any, cond dbdriver.Condition) (map[string]any, error)
	DeleteItemConditional(ctx context.Context, table string, key map[string]any, cond dbdriver.Condition) (map[string]any, error)
	UpdateItemConditional(
		ctx context.Context, input dbdriver.UpdateItemInput, cond dbdriver.Condition,
	) (updated, old map[string]any, err error)
	TransactWrite(ctx context.Context, ops []dbdriver.TransactOp, clientRequestToken string) error
	ValidateBatchWrite(ctx context.Context, table string, puts, deletes []map[string]any) error
}

// Handler serves DynamoDB JSON-RPC requests against a database.Database driver.
type Handler struct {
	db dbdriver.Database
}

// writer returns the atomic conditional-write capability. The AWS mock always
// implements it; a driver that does not is a programming error (the AWS wire
// handler is only ever wired to the AWS mock).
func (h *Handler) writer() conditionalWriter {
	w, ok := h.db.(conditionalWriter)
	if !ok {
		panic("dynamodb: driver does not implement conditionalWriter")
	}

	return w
}

// writeConditionalCheckFailed emits the ConditionalCheckFailedException. When the
// request asked for ReturnValuesOnConditionCheckFailure=ALL_OLD and a conflicting
// item exists, it is echoed in the exception's Item member.
func writeConditionalCheckFailed(w http.ResponseWriter, conflict map[string]any, returnValuesOnCondFail string) {
	var extra map[string]any
	if strings.EqualFold(returnValuesOnCondFail, "ALL_OLD") && conflict != nil {
		extra = map[string]any{"Item": toWireItem(conflict)}
	}

	awsjson.WriteErrorFields(w, http.StatusBadRequest,
		"ConditionalCheckFailedException", "The conditional request failed", extra)
}

// handleConditionalError writes the response for an error returned by a
// conditional write, returning true when it handled one. A
// *dbdriver.ConditionalCheckFailed becomes a ConditionalCheckFailedException;
// anything else is mapped by writeErr.
func handleConditionalError(w http.ResponseWriter, err error, returnValuesOnCondFail string) bool {
	if err == nil {
		return false
	}

	var ccf *dbdriver.ConditionalCheckFailed
	if errors.As(err, &ccf) {
		writeConditionalCheckFailed(w, ccf.Item, returnValuesOnCondFail)
		return true
	}

	writeErr(w, err)

	return true
}

// New returns a DynamoDB handler backed by db.
func New(db dbdriver.Database) *Handler {
	return &Handler{db: db}
}

// Matches returns true for DynamoDB-shaped requests, identified by an
// X-Amz-Target header of "DynamoDB_20120810.<Operation>".
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: iamServicePrefix, Match: server.Match{TargetPrefix: targetPrefix}}}
}

// ServeHTTP dispatches DynamoDB operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	routes := []func(http.ResponseWriter, *http.Request, string) bool{
		h.routeTables, h.routeItems, h.routeBatch, h.routeTags, h.routeTTL,
		h.routeBackups, h.routeGlobalTables, h.routeKinesis,
		h.routeContributorInsights, h.routeLimits,
	}

	for _, route := range routes {
		if route(w, r, op) {
			return
		}
	}

	awsjson.WriteError(w, http.StatusBadRequest,
		"UnknownOperationException", "unknown operation: "+op)
}

func (h *Handler) routeTables(w http.ResponseWriter, r *http.Request, op string) bool {
	switch op {
	case "CreateTable":
		h.createTable(w, r)
	case "DeleteTable":
		h.deleteTable(w, r)
	case "DescribeTable":
		h.describeTable(w, r)
	case "UpdateTable":
		h.updateTable(w, r)
	case "DescribeContinuousBackups":
		h.describeContinuousBackups(w, r)
	case "UpdateContinuousBackups":
		h.updateContinuousBackups(w, r)
	case "ListTables":
		h.listTables(w, r)
	default:
		return false
	}

	return true
}

func (h *Handler) routeItems(w http.ResponseWriter, r *http.Request, op string) bool {
	switch op {
	case "PutItem":
		h.putItem(w, r)
	case "GetItem":
		h.getItem(w, r)
	case "DeleteItem":
		h.deleteItem(w, r)
	case "UpdateItem":
		h.updateItem(w, r)
	case "Query":
		h.query(w, r)
	case "Scan":
		h.scan(w, r)
	default:
		return false
	}

	return true
}

func (h *Handler) routeBatch(w http.ResponseWriter, r *http.Request, op string) bool {
	switch op {
	case "BatchWriteItem":
		h.batchWriteItem(w, r)
	case "BatchGetItem":
		h.batchGetItem(w, r)
	case "TransactWriteItems":
		h.transactWriteItems(w, r)
	case "TransactGetItems":
		h.transactGetItems(w, r)
	default:
		return false
	}

	return true
}

// createTableRequest is the CreateTable wire input, decoded once and mapped to
// a driver TableConfig by buildCreateConfig.
type createTableRequest struct {
	TableName string `json:"TableName"`
	KeySchema []struct {
		AttributeName string `json:"AttributeName"`
		KeyType       string `json:"KeyType"`
	} `json:"KeySchema"`
	AttributeDefinitions []struct {
		AttributeName string `json:"AttributeName"`
		AttributeType string `json:"AttributeType"`
	} `json:"AttributeDefinitions"`
	BillingMode           string `json:"BillingMode"`
	ProvisionedThroughput struct {
		ReadCapacityUnits  int64 `json:"ReadCapacityUnits"`
		WriteCapacityUnits int64 `json:"WriteCapacityUnits"`
	} `json:"ProvisionedThroughput"`
	GlobalSecondaryIndexes []secondaryIndexJSON `json:"GlobalSecondaryIndexes"`
	LocalSecondaryIndexes  []secondaryIndexJSON `json:"LocalSecondaryIndexes"`
	StreamSpecification    *struct {
		StreamEnabled  bool   `json:"StreamEnabled"`
		StreamViewType string `json:"StreamViewType"`
	} `json:"StreamSpecification"`
	DeletionProtectionEnabled bool      `json:"DeletionProtectionEnabled"`
	TableClass                string    `json:"TableClass"`
	Tags                      []tagJSON `json:"Tags"`
}

func (h *Handler) createTable(w http.ResponseWriter, r *http.Request) {
	var req createTableRequest

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	// CreateTable accepts the table ARN in place of the name; keep only the name.
	req.TableName = tableNameFromARN(req.TableName)

	if err := validateTableName(req.TableName); err != nil {
		writeErr(w, err)
		return
	}

	if err := validateCreateTableSchema(&req); err != nil {
		writeErr(w, err)
		return
	}

	effectiveBilling := req.BillingMode
	if effectiveBilling == "" {
		effectiveBilling = billingProvisioned
	}

	if err := validateProvisionedThroughput(effectiveBilling,
		req.ProvisionedThroughput.ReadCapacityUnits, req.ProvisionedThroughput.WriteCapacityUnits); err != nil {
		writeErr(w, err)
		return
	}

	for i := range req.GlobalSecondaryIndexes {
		if err := validateGSIThroughput(effectiveBilling, &req.GlobalSecondaryIndexes[i]); err != nil {
			writeErr(w, err)
			return
		}
	}

	if err := h.db.CreateTable(r.Context(), buildCreateConfig(&req)); err != nil {
		writeErr(w, err)
		return
	}

	if !h.applyCreateTags(r, w, req.TableName, req.Tags) {
		return
	}

	// Re-describe to pick up the ARN and creation time the provider assigned.
	full, err := h.db.DescribeTable(r.Context(), req.TableName)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{"TableDescription": h.describeTableShape(full)})
}

// buildCreateConfig maps a decoded CreateTable request onto a driver
// TableConfig (keys, attributes, secondary indexes and the stream spec).
func buildCreateConfig(req *createTableRequest) dbdriver.TableConfig {
	cfg := dbdriver.TableConfig{
		Name:                      req.TableName,
		BillingMode:               req.BillingMode,
		ReadCapacityUnits:         req.ProvisionedThroughput.ReadCapacityUnits,
		WriteCapacityUnits:        req.ProvisionedThroughput.WriteCapacityUnits,
		DeletionProtectionEnabled: req.DeletionProtectionEnabled,
		TableClass:                req.TableClass,
	}

	for _, gsi := range req.GlobalSecondaryIndexes {
		pk, sk := indexKeys(gsi)
		cfg.GSIs = append(cfg.GSIs, dbdriver.GSIConfig{
			Name: gsi.IndexName, PartitionKey: pk, SortKey: sk,
			Projection: gsi.Projection.ProjectionType, NonKeyAttributes: gsi.Projection.NonKeyAttributes,
		})
	}

	for _, lsi := range req.LocalSecondaryIndexes {
		_, sk := indexKeys(lsi)
		cfg.LSIs = append(cfg.LSIs, dbdriver.LSIConfig{
			Name: lsi.IndexName, SortKey: sk,
			Projection: lsi.Projection.ProjectionType, NonKeyAttributes: lsi.Projection.NonKeyAttributes,
		})
	}

	if req.StreamSpecification != nil && req.StreamSpecification.StreamEnabled {
		cfg.StreamEnabled = true
		cfg.StreamViewType = req.StreamSpecification.StreamViewType
	}

	cfg.PartitionKey, cfg.SortKey = keySchemaKeys(req)

	for _, ad := range req.AttributeDefinitions {
		cfg.Attributes = append(cfg.Attributes,
			dbdriver.AttributeDef{Name: ad.AttributeName, Type: ad.AttributeType})
	}

	return cfg
}

// Real DynamoDB allows table names of 3 to 255 characters from [a-zA-Z0-9_.-].
const (
	minTableNameLength = 3
	maxTableNameLength = 255
)

var tableNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// tableNameFromARN returns the table name of a DynamoDB table ARN
// (arn:aws:dynamodb:<region>:<account>:table/<name>); any other value comes
// back unchanged.
func tableNameFromARN(name string) string {
	if !strings.HasPrefix(name, "arn:") {
		return name
	}

	if i := strings.Index(name, ":table/"); i >= 0 {
		return name[i+len(":table/"):]
	}

	return name
}

// validateTableName rejects a CreateTable name DynamoDB would, with the wording
// of its ValidationException.
func validateTableName(name string) error {
	switch {
	case len(name) < minTableNameLength:
		return cerrors.Newf(cerrors.InvalidArgument,
			"1 validation error detected: Value '%s' at 'tableName' failed to satisfy constraint: "+
				"Member must have length greater than or equal to %d", name, minTableNameLength)
	case len(name) > maxTableNameLength:
		return cerrors.Newf(cerrors.InvalidArgument,
			"1 validation error detected: Value '%s' at 'tableName' failed to satisfy constraint: "+
				"Member must have length less than or equal to %d", name, maxTableNameLength)
	case !tableNamePattern.MatchString(name):
		return cerrors.Newf(cerrors.InvalidArgument,
			"1 validation error detected: Value '%s' at 'tableName' failed to satisfy constraint: "+
				"Member must satisfy regular expression pattern: [a-zA-Z0-9_.-]+", name)
	}

	return nil
}

// validateCreateTableSchema enforces the DynamoDB cross-check between KeySchema
// and AttributeDefinitions: every attribute named in the table key schema or any
// secondary-index key schema must be defined in AttributeDefinitions, and every
// AttributeDefinition must be used by some key. AWS rejects a violation with a
// ValidationException carrying the exact wording matched here.
func validateCreateTableSchema(req *createTableRequest) error {
	keyAttrs := map[string]struct{}{}

	for _, ks := range req.KeySchema {
		keyAttrs[ks.AttributeName] = struct{}{}
	}

	for _, idx := range append(append([]secondaryIndexJSON{}, req.GlobalSecondaryIndexes...), req.LocalSecondaryIndexes...) {
		for _, ks := range idx.KeySchema {
			keyAttrs[ks.AttributeName] = struct{}{}
		}
	}

	defined := map[string]struct{}{}
	for _, ad := range req.AttributeDefinitions {
		defined[ad.AttributeName] = struct{}{}
	}

	if missing := firstMissing(keyAttrs, defined); missing != "" {
		return cerrors.Newf(cerrors.InvalidArgument,
			"One or more parameter values were invalid: "+
				"Some index key attributes are not defined in AttributeDefinitions. Missing attributes: %s", missing)
	}

	if unused := firstMissing(defined, keyAttrs); unused != "" {
		return cerrors.New(cerrors.InvalidArgument,
			"One or more parameter values were invalid: "+
				"Number of attributes in KeySchema does not exactly match number of attributes defined in AttributeDefinitions")
	}

	return nil
}

// firstMissing returns one name present in want but absent from have, or "".
func firstMissing(want, have map[string]struct{}) string {
	for name := range want {
		if _, ok := have[name]; !ok {
			return name
		}
	}

	return ""
}

// keySchemaKeys resolves the table's partition and sort key from the request
// key schema.
func keySchemaKeys(req *createTableRequest) (partitionKey, sortKey string) {
	for _, ks := range req.KeySchema {
		if ks.KeyType == keyTypeHash {
			partitionKey = ks.AttributeName
		}

		if ks.KeyType == keyTypeRange {
			sortKey = ks.AttributeName
		}
	}

	return partitionKey, sortKey
}

// secondaryIndexJSON is the shared wire shape of a GSI or LSI on CreateTable.
// ProvisionedThroughput is only meaningful for a GSI (an LSI always shares the
// base table's throughput and never carries its own). validateGSIThroughput
// is the only reader of this field.
type secondaryIndexJSON struct {
	IndexName string `json:"IndexName"`
	KeySchema []struct {
		AttributeName string `json:"AttributeName"`
		KeyType       string `json:"KeyType"`
	} `json:"KeySchema"`
	Projection struct {
		ProjectionType   string   `json:"ProjectionType"`
		NonKeyAttributes []string `json:"NonKeyAttributes"`
	} `json:"Projection"`
	ProvisionedThroughput struct {
		ReadCapacityUnits  int64 `json:"ReadCapacityUnits"`
		WriteCapacityUnits int64 `json:"WriteCapacityUnits"`
	} `json:"ProvisionedThroughput"`
}

// validateGSIThroughput enforces the same PROVISIONED/PAY_PER_REQUEST
// throughput rule as validateProvisionedThroughput, but per GSI: on a
// PROVISIONED table each GSI must declare its own valid (>=1) RCU/WCU, and on
// a PAY_PER_REQUEST table no GSI may declare any. LSIs are never checked, so
// callers must not pass one here.
func validateGSIThroughput(billingMode string, gsi *secondaryIndexJSON) error {
	return validateProvisionedThroughput(billingMode,
		gsi.ProvisionedThroughput.ReadCapacityUnits, gsi.ProvisionedThroughput.WriteCapacityUnits)
}

// indexKeys extracts the HASH/RANGE attribute names from an index key schema.
func indexKeys(idx secondaryIndexJSON) (partitionKey, sortKey string) {
	for _, ks := range idx.KeySchema {
		if ks.KeyType == keyTypeHash {
			partitionKey = ks.AttributeName
		}

		if ks.KeyType == keyTypeRange {
			sortKey = ks.AttributeName
		}
	}

	return partitionKey, sortKey
}

// applyCreateTags applies tags supplied on CreateTable so ListTagsOfResource
// returns them, matching real DynamoDB (which tags at create time). It writes
// the error response and returns false on failure.
func (h *Handler) applyCreateTags(r *http.Request, w http.ResponseWriter, table string, tags []tagJSON) bool {
	if len(tags) == 0 {
		return true
	}

	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[t.Key] = t.Value
	}

	if err := h.db.TagResource(r.Context(), table, m); err != nil {
		writeErr(w, err)
		return false
	}

	return true
}

// tableStatusReader is the optional provider capability that reports a table's
// and its GSIs' live lifecycle status (CREATING/UPDATING/ACTIVE). Discovered by
// type assertion so it stays off the cross-cloud Database interface; only the
// AWS mock implements it. A provider without it (or with async settling
// disabled) reports ACTIVE, which is why tableDescription still defaults every
// status to ACTIVE and this overlay only ever narrows it to a transient value.
type tableStatusReader interface {
	TableStatus(table string) string
	GSIStatus(table, index string) string
}

// describeTable builds the TableDescription for a table, overlaying the live
// table/GSI lifecycle status from the optional tableStatusReader capability onto
// the ACTIVE default tableDescription emits. With async settling off (the
// default) the accessors return ACTIVE, so the shape is byte-for-byte unchanged.
func (h *Handler) describeTableShape(cfg *dbdriver.TableConfig) map[string]any {
	td := tableDescription(cfg)

	reader, ok := h.db.(tableStatusReader)
	if !ok {
		return td
	}

	td["TableStatus"] = reader.TableStatus(cfg.Name)

	if gsis, ok := td["GlobalSecondaryIndexes"].([]map[string]any); ok {
		for _, gsi := range gsis {
			name, _ := gsi["IndexName"].(string)
			gsi["IndexStatus"] = reader.GSIStatus(cfg.Name, name)
		}
	}

	return td
}

// tableClass resolves the stored table class to the value DescribeTable
// reports, defaulting an unset class to STANDARD as real DynamoDB does.
func tableClass(stored string) string {
	if stored == "" {
		return tableClassStandard
	}

	return stored
}

// tableDescription builds the DynamoDB TableDescription wire shape that both
// CreateTable and DescribeTable return, including the fields an IaC client reads
// back (ARN, creation time, attribute definitions, billing mode). It reports
// every status as ACTIVE; describeTableShape overlays any transient
// CREATING/UPDATING status from the provider.
func tableDescription(cfg *dbdriver.TableConfig) map[string]any {
	keySchema := []map[string]string{{"AttributeName": cfg.PartitionKey, "KeyType": keyTypeHash}}
	if cfg.SortKey != "" {
		keySchema = append(keySchema, map[string]string{"AttributeName": cfg.SortKey, "KeyType": keyTypeRange})
	}

	attrs := make([]map[string]string, 0, len(cfg.Attributes))
	for _, a := range cfg.Attributes {
		attrs = append(attrs, map[string]string{"AttributeName": a.Name, "AttributeType": a.Type})
	}

	billing := cfg.BillingMode
	if billing == "" {
		billing = billingProvisioned
	}

	td := map[string]any{
		"TableName":            cfg.Name,
		"TableStatus":          "ACTIVE",
		"TableArn":             cfg.TableArn,
		"TableId":              cfg.TableID,
		"CreationDateTime":     cfg.CreatedAtUnix,
		"KeySchema":            keySchema,
		"AttributeDefinitions": attrs,
		"ItemCount":            0,
		"TableSizeBytes":       0,
		"BillingModeSummary":   map[string]any{"BillingMode": billing},
		// Real DescribeTable always reports these two. Omitting them makes the
		// Terraform provider read the default and, when the config sets a
		// non-default value, produce a perpetual diff that never converges.
		"DeletionProtectionEnabled": cfg.DeletionProtectionEnabled,
		"TableClassSummary":         map[string]any{"TableClass": tableClass(cfg.TableClass)},
		// Real DescribeTable always reports a WarmThroughput block with a terminal
		// Status. Provider 6.x's waitTableActive gates on it, so omitting it makes
		// the create waiter poll DescribeTable forever even though TableStatus is
		// ACTIVE.
		"WarmThroughput": warmThroughput(),
	}

	if billing == billingProvisioned {
		td["ProvisionedThroughput"] = map[string]any{
			"ReadCapacityUnits":      cfg.ReadCapacityUnits,
			"WriteCapacityUnits":     cfg.WriteCapacityUnits,
			"NumberOfDecreasesToday": 0,
		}
	}

	if gsis := gsiDescriptions(cfg, billing); len(gsis) > 0 {
		td["GlobalSecondaryIndexes"] = gsis
	}

	if lsis := lsiDescriptions(cfg); len(lsis) > 0 {
		td["LocalSecondaryIndexes"] = lsis
	}

	if cfg.StreamEnabled {
		td["StreamSpecification"] = map[string]any{
			"StreamEnabled":  true,
			"StreamViewType": cfg.StreamViewType,
		}
		td["LatestStreamArn"] = cfg.StreamArn
		td["LatestStreamLabel"] = cfg.StreamLabel
	}

	return td
}

// lsiDescriptions builds the LocalSecondaryIndexes wire block echoed by
// CreateTable/DescribeTable so an IaC-declared LSI round-trips. An LSI shares
// the table partition key and adds its own sort key.
func lsiDescriptions(cfg *dbdriver.TableConfig) []map[string]any {
	out := make([]map[string]any, 0, len(cfg.LSIs))

	for _, lsi := range cfg.LSIs {
		keySchema := []map[string]string{
			{"AttributeName": cfg.PartitionKey, "KeyType": keyTypeHash},
			{"AttributeName": lsi.SortKey, "KeyType": keyTypeRange},
		}

		out = append(out, map[string]any{
			"IndexName":      lsi.Name,
			"KeySchema":      keySchema,
			"Projection":     projectionBlock(lsi.Projection, lsi.NonKeyAttributes),
			"IndexArn":       cfg.TableArn + "/index/" + lsi.Name,
			"ItemCount":      0,
			"IndexSizeBytes": 0,
		})
	}

	return out
}

// gsiDescriptions builds the GlobalSecondaryIndexes wire block echoed by
// CreateTable/DescribeTable so an IaC-declared index round-trips (and Query can
// target it via IndexName).
func gsiDescriptions(cfg *dbdriver.TableConfig, billing string) []map[string]any {
	out := make([]map[string]any, 0, len(cfg.GSIs))

	for _, gsi := range cfg.GSIs {
		keySchema := []map[string]string{{"AttributeName": gsi.PartitionKey, "KeyType": keyTypeHash}}
		if gsi.SortKey != "" {
			keySchema = append(keySchema, map[string]string{"AttributeName": gsi.SortKey, "KeyType": keyTypeRange})
		}

		desc := map[string]any{
			"IndexName":      gsi.Name,
			"IndexStatus":    "ACTIVE",
			"KeySchema":      keySchema,
			"Projection":     projectionBlock(gsi.Projection, gsi.NonKeyAttributes),
			"IndexArn":       cfg.TableArn + "/index/" + gsi.Name,
			"ItemCount":      0,
			"IndexSizeBytes": 0,
		}

		// Real AWS attaches ProvisionedThroughput to every GSI, including on a
		// PAY_PER_REQUEST table where the capacities read back as zero. Omitting it
		// there makes the Terraform provider blank the whole index element (name
		// included), producing a perpetual add/remove diff, so emit zeros.
		if billing == billingProvisioned {
			desc["ProvisionedThroughput"] = map[string]any{
				"ReadCapacityUnits":      cfg.ReadCapacityUnits,
				"WriteCapacityUnits":     cfg.WriteCapacityUnits,
				"NumberOfDecreasesToday": 0,
			}
		} else {
			desc["ProvisionedThroughput"] = map[string]any{
				"ReadCapacityUnits":      0,
				"WriteCapacityUnits":     0,
				"NumberOfDecreasesToday": 0,
			}
		}

		// Each GSI carries its own terminal WarmThroughput, mirroring the table's,
		// so an index-status waiter completes.
		desc["WarmThroughput"] = warmThroughput()

		out = append(out, desc)
	}

	return out
}

func (h *Handler) deleteTable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName string `json:"TableName"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	// Describe before deleting so the response carries the real ARN, key schema
	// and attribute definitions a client reads back, not a name-only stub.
	full, err := h.db.DescribeTable(r.Context(), req.TableName)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.db.DeleteTable(r.Context(), req.TableName); err != nil {
		writeErr(w, err)
		return
	}

	desc := tableDescription(full)
	desc["TableStatus"] = "DELETING"

	wire.WriteJSON(w, map[string]any{"TableDescription": desc})
}

func (h *Handler) describeTable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName string `json:"TableName"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	cfg, err := h.db.DescribeTable(r.Context(), req.TableName)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{"Table": h.describeTableShape(cfg)})
}

// describeContinuousBackups reports the table's point-in-time recovery state.
// IaC clients read this on every table refresh; without it the read errors.
// ContinuousBackups is always enabled on a real table, so only the PITR sub-
// status tracks the UpdateContinuousBackups toggle.
func (h *Handler) describeContinuousBackups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName string `json:"TableName"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if _, err := h.db.DescribeTable(r.Context(), req.TableName); err != nil {
		writeErr(w, err)
		return
	}

	enabled := h.pitrEnabled(r.Context(), req.TableName)

	wire.WriteJSON(w, map[string]any{
		"ContinuousBackupsDescription": map[string]any{
			"ContinuousBackupsStatus":        statusEnabled,
			"PointInTimeRecoveryDescription": h.pitrRecoveryDescription(r.Context(), req.TableName, enabled),
		},
	})
}

func (h *Handler) listTables(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExclusiveStartTableName string `json:"ExclusiveStartTableName"`
		Limit                   *int   `json:"Limit"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	tables, err := h.db.ListTables(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	// DynamoDB returns table names in a stable (sorted) order so that
	// ExclusiveStartTableName/LastEvaluatedTableName pagination is repeatable.
	// The driver hands names back in map-iteration order, so sort here.
	sort.Strings(tables)

	// ExclusiveStartTableName resumes after the named table (exclusive).
	if req.ExclusiveStartTableName != "" {
		idx := sort.SearchStrings(tables, req.ExclusiveStartTableName)
		if idx < len(tables) && tables[idx] == req.ExclusiveStartTableName {
			idx++
		}

		tables = tables[idx:]
	}

	// Limit is optional; when present it must be within [1,100]. Out-of-range
	// values are rejected with a ValidationException, matching real DynamoDB,
	// rather than being silently clamped to the 100 default.
	limit := listTablesMaxPageSize

	if req.Limit != nil {
		switch {
		case *req.Limit < 1:
			awsjson.WriteError(w, http.StatusBadRequest, "ValidationException",
				fmt.Sprintf("1 validation error detected: Value '%d' at 'limit' failed to satisfy constraint: "+
					"Member must have value greater than or equal to 1", *req.Limit))

			return
		case *req.Limit > listTablesMaxPageSize:
			awsjson.WriteError(w, http.StatusBadRequest, "ValidationException",
				fmt.Sprintf("1 validation error detected: Value '%d' at 'limit' failed to satisfy constraint: "+
					"Member must have value less than or equal to 100", *req.Limit))

			return
		default:
			limit = *req.Limit
		}
	}

	resp := map[string]any{}

	if len(tables) > limit {
		page := tables[:limit]
		resp["TableNames"] = page
		resp["LastEvaluatedTableName"] = page[len(page)-1]
	} else {
		resp["TableNames"] = tables
	}

	wire.WriteJSON(w, resp)
}

// writeItemRequest is the shared wire shape of PutItem and DeleteItem: both carry
// a ConditionExpression plus the ReturnValues / ReturnValuesOnConditionCheckFailure
// controls. PutItem populates Item (the full item); DeleteItem populates Key.
type writeItemRequest struct {
	TableName                 string            `json:"TableName"`
	Item                      map[string]any    `json:"Item"`
	Key                       map[string]any    `json:"Key"`
	ConditionExpression       string            `json:"ConditionExpression"`
	ExpressionAttributeNames  map[string]string `json:"ExpressionAttributeNames"`
	ExpressionAttributeValues map[string]any    `json:"ExpressionAttributeValues"`
	ReturnValues              string            `json:"ReturnValues"`
	ReturnConsumedCapacity    string            `json:"ReturnConsumedCapacity"`

	ReturnValuesOnConditionCheckFailure string `json:"ReturnValuesOnConditionCheckFailure"`
	legacyExpected
}

// condition builds the driver Condition carried down for atomic evaluation, from
// either ConditionExpression or the legacy Expected map.
func (req *writeItemRequest) condition() (dbdriver.Condition, error) {
	if err := checkParameterMix(false, req.Expected != nil, false, req.ConditionExpression != ""); err != nil {
		return dbdriver.Condition{}, err
	}

	if req.Expected != nil {
		return req.legacyExpected.condition()
	}

	return dbdriver.Condition{
		Expression: req.ConditionExpression,
		Names:      req.ExpressionAttributeNames,
		Values:     fromWireItem(req.ExpressionAttributeValues),
	}, nil
}

// writeConditionalResult writes the response shared by PutItem and DeleteItem: it
// maps a failed condition to ConditionalCheckFailedException, otherwise echoes the
// prior item under ReturnValues=ALL_OLD plus the consumed-capacity block. old is
// the item as it stood before the (successful) mutation.
func writeConditionalResult(w http.ResponseWriter, req *writeItemRequest, old map[string]any, err error) {
	if handleConditionalError(w, err, req.ReturnValuesOnConditionCheckFailure) {
		return
	}

	resp := map[string]any{}
	if old != nil && strings.EqualFold(req.ReturnValues, "ALL_OLD") {
		resp["Attributes"] = toWireItem(old)
	}

	addConsumedCapacity(resp, req.ReturnConsumedCapacity, req.TableName)
	wire.WriteJSON(w, resp)
}

func (h *Handler) putItem(w http.ResponseWriter, r *http.Request) {
	var req writeItemRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	// The condition is evaluated and the write applied atomically inside the
	// provider (single lock hold), so two concurrent conditional puts on one key
	// cannot both succeed.
	cond, err := req.condition()
	if err != nil {
		writeErr(w, err)
		return
	}

	old, err := h.writer().PutItemConditional(r.Context(), req.TableName, fromWireItem(req.Item), cond)
	writeConditionalResult(w, &req, old, err)
}

func (h *Handler) getItem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName                string            `json:"TableName"`
		Key                      map[string]any    `json:"Key"`
		ProjectionExpression     string            `json:"ProjectionExpression"`
		ExpressionAttributeNames map[string]string `json:"ExpressionAttributeNames"`
		ReturnConsumedCapacity   string            `json:"ReturnConsumedCapacity"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	key := fromWireItem(req.Key)

	// Validate the projection before the lookup so a malformed expression is a
	// ValidationException regardless of whether the item exists, matching real
	// DynamoDB.
	paths, perr := expr.ParseProjection(req.ProjectionExpression, req.ExpressionAttributeNames)
	if perr != nil {
		writeErr(w, perr)
		return
	}

	// A GetItem against a table that does not exist is a ResourceNotFoundException
	// in real DynamoDB, distinct from a missing item, which returns an empty
	// (200) response. Resolve the table first so the two cases don't conflate.
	if _, terr := h.db.DescribeTable(r.Context(), req.TableName); terr != nil {
		writeErr(w, terr)
		return
	}

	resp := map[string]any{}
	addConsumedCapacity(resp, req.ReturnConsumedCapacity, req.TableName)

	item, err := h.db.GetItem(r.Context(), req.TableName, key)
	if err != nil {
		// DynamoDB returns an empty response for missing items, not an error.
		if cerrors.IsNotFound(err) {
			wire.WriteJSON(w, resp)
			return
		}

		writeErr(w, err)

		return
	}

	if item != nil {
		resp["Item"] = toWireItem(expr.Project(item, paths))
	}

	wire.WriteJSON(w, resp)
}

// addConsumedCapacity adds a ConsumedCapacity block to resp when the request
// asked for it (ReturnConsumedCapacity=TOTAL or INDEXES). The emulator charges a
// nominal one capacity unit. That is enough for clients that assert the field
// is present and non-nil, as real SDK cost-tracking code does.
func addConsumedCapacity(resp map[string]any, returnConsumed, table string) {
	if !strings.EqualFold(returnConsumed, "TOTAL") && !strings.EqualFold(returnConsumed, "INDEXES") {
		return
	}

	resp["ConsumedCapacity"] = map[string]any{
		"TableName":     table,
		"CapacityUnits": 1.0,
	}
}

func (h *Handler) deleteItem(w http.ResponseWriter, r *http.Request) {
	var req writeItemRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	// Condition eval + delete are atomic inside the provider (single lock hold).
	cond, err := req.condition()
	if err != nil {
		writeErr(w, err)
		return
	}

	old, err := h.writer().DeleteItemConditional(r.Context(), req.TableName, fromWireItem(req.Key), cond)
	writeConditionalResult(w, &req, old, err)
}

func (h *Handler) query(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName                 string            `json:"TableName"`
		KeyConditionExpression    string            `json:"KeyConditionExpression"`
		FilterExpression          string            `json:"FilterExpression"`
		ProjectionExpression      string            `json:"ProjectionExpression"`
		ExpressionAttributeValues map[string]any    `json:"ExpressionAttributeValues"`
		ExpressionAttributeNames  map[string]string `json:"ExpressionAttributeNames"`
		Limit                     int               `json:"Limit"`
		ScanIndexForward          *bool             `json:"ScanIndexForward"`
		IndexName                 string            `json:"IndexName"`
		ExclusiveStartKey         map[string]any    `json:"ExclusiveStartKey"`
		ReturnConsumedCapacity    string            `json:"ReturnConsumedCapacity"`
		Select                    string            `json:"Select"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if serr := validateSelect(req.Select, req.ProjectionExpression, req.IndexName); serr != nil {
		writeErr(w, serr)
		return
	}

	vals := fromWireItem(req.ExpressionAttributeValues)

	kc, err := parseKeyCondition(req.KeyConditionExpression, vals, req.ExpressionAttributeNames)
	if err != nil {
		writeErr(w, err)
		return
	}

	forward := true
	if req.ScanIndexForward != nil {
		forward = *req.ScanIndexForward
	}

	// Flow the raw FilterExpression (post key-condition) to the driver, which
	// parses and evaluates it with full grammar fidelity. The KeyCondition
	// path is unchanged.
	result, err := h.db.Query(r.Context(), dbdriver.QueryInput{
		Table:               req.TableName,
		IndexName:           req.IndexName,
		KeyCondition:        kc,
		FilterExpression:    req.FilterExpression,
		ExprNames:           req.ExpressionAttributeNames,
		ExprValues:          vals,
		Limit:               req.Limit,
		SortDescending:      !forward,
		ExclusiveStartKey:   fromWireItem(req.ExclusiveStartKey),
		ProjectionRequested: req.ProjectionExpression != "",
	})
	if err != nil {
		h.writeIndexedReadErr(r.Context(), w, err, req.TableName, req.IndexName)
		return
	}

	paths, perr := expr.ParseProjection(req.ProjectionExpression, req.ExpressionAttributeNames)
	if perr != nil {
		writeErr(w, perr)
		return
	}

	items := make([]map[string]any, 0, len(result.Items))
	for _, item := range result.Items {
		items = append(items, toWireItem(expr.Project(item, paths)))
	}

	resp := map[string]any{
		"Items":        selectItems(req.Select, items),
		"Count":        len(items),
		"ScannedCount": result.ScannedCount,
	}
	if result.LastEvaluatedKey != nil {
		resp["LastEvaluatedKey"] = toWireItem(result.LastEvaluatedKey)
	}

	addConsumedCapacity(resp, req.ReturnConsumedCapacity, req.TableName)
	wire.WriteJSON(w, resp)
}

// Sort-key operators emitted for the function/keyword forms of a
// KeyConditionExpression. Relational operators (= < <= > >=) flow through as
// their literal token.
// parseKeyCondition parses a KeyConditionExpression into a driver KeyCondition.
// It delegates to the shared expr parser, which uses the real lexer (so it is
// tolerant of spacing) and enforces the restricted key grammar: equality on the
// partition key and one optional sort-key condition (relational, BETWEEN or
// begins_with). The sort-key attribute name is derived by the provider from the
// table's key schema, so it is not carried on the returned condition.
func parseKeyCondition(
	keyExpr string,
	vals map[string]any,
	names map[string]string,
) (dbdriver.KeyCondition, error) {
	kc, err := expr.ParseKeyCondition(keyExpr, names, vals)
	if err != nil {
		return dbdriver.KeyCondition{}, err
	}

	return dbdriver.KeyCondition{
		PartitionKey: kc.PartitionKey,
		PartitionVal: kc.PartitionVal,
		SortOp:       kc.SortOp,
		SortVal:      kc.SortVal,
		SortValEnd:   kc.SortValEnd,
	}, nil
}

// writeErr maps CloudEmu errors to DynamoDB HTTP error responses.
func writeErr(w http.ResponseWriter, err error) {
	msg := errMessage(err)

	switch {
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceNotFoundException", msg)
	case cerrors.IsAlreadyExists(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ResourceInUseException", msg)
	case cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, "InternalServerError", msg)
	}
}

// writeIndexedReadErr maps a Query/Scan error. The portable driver contract
// reports an unknown IndexName as NotFound, but real DynamoDB answers it as a
// ValidationException (the request is malformed, not the resource missing); a
// missing table stays ResourceNotFoundException.
func (h *Handler) writeIndexedReadErr(ctx context.Context, w http.ResponseWriter, err error, table, index string) {
	if index != "" && cerrors.IsNotFound(err) {
		if cfg, derr := h.db.DescribeTable(ctx, table); derr == nil && !hasIndex(cfg, index) {
			awsjson.WriteError(w, http.StatusBadRequest, "ValidationException",
				"The table does not have the specified index: "+index)

			return
		}
	}

	writeErr(w, err)
}

// hasIndex reports whether the table defines a GSI or LSI with the given name.
func hasIndex(cfg *dbdriver.TableConfig, index string) bool {
	for i := range cfg.GSIs {
		if cfg.GSIs[i].Name == index {
			return true
		}
	}

	for i := range cfg.LSIs {
		if cfg.LSIs[i].Name == index {
			return true
		}
	}

	return false
}

// errMessage returns the human-readable message for a cloudemu error without
// the internal "Code: " prefix that Error() prepends. Real DynamoDB error
// messages carry no such prefix, so surfacing it would leak an internal detail.
func errMessage(err error) string {
	var e *cerrors.Error
	if errors.As(err, &e) {
		return e.Message
	}

	return err.Error()
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return iamServicePrefix }

// iamServicePrefix is the IAM namespace of the DynamoDB and DynamoDB Streams
// actions.
const iamServicePrefix = "dynamodb"
