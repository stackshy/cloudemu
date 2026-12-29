package dynamodb

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// throughputUpdater is the optional provider capability UpdateTable needs to
// change a table's billing mode / provisioned throughput. Discovered by type
// assertion so it stays off the cross-cloud Database interface (only the AWS
// mock implements it).
type throughputUpdater interface {
	UpdateThroughput(ctx context.Context, table, billingMode string, rcu, wcu int64) error
}

// pitrController is the optional provider capability backing
// UpdateContinuousBackups / DescribeContinuousBackups.
type pitrController interface {
	SetPITR(ctx context.Context, table string, enabled bool) error
	GetPITR(ctx context.Context, table string) (bool, error)
}

// attributeDefinitionSyncer is the optional provider capability UpdateTable uses
// to reconcile a table's attribute definitions after a GSI add/delete. Only the
// AWS mock implements it, so it stays off the cross-cloud Database interface.
type attributeDefinitionSyncer interface {
	SyncAttributeDefinitions(ctx context.Context, table string, defs []dbdriver.AttributeDef) error
}

// tableSettingsUpdater is the optional provider capability UpdateTable needs to
// change a table's metadata settings (table class, deletion protection).
// Discovered by type assertion so it stays off the cross-cloud Database
// interface (only the AWS mock implements it).
type tableSettingsUpdater interface {
	UpdateTableSettings(ctx context.Context, table, tableClass string, deletionProtection *bool) error
}

// updateTable handles UpdateTable: billing/throughput changes, GSI create/delete
// updates and stream enable/disable. It returns the refreshed TableDescription,
// matching real DynamoDB. Without it the SDK sees UnknownOperationException and
// every throughput/GSI/stream mutation fails.
func (h *Handler) updateTable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName             string        `json:"TableName"`
		BillingMode           string        `json:"BillingMode"`
		AttributeDefinitions  []attrDefJSON `json:"AttributeDefinitions"`
		ProvisionedThroughput *struct {
			ReadCapacityUnits  int64 `json:"ReadCapacityUnits"`
			WriteCapacityUnits int64 `json:"WriteCapacityUnits"`
		} `json:"ProvisionedThroughput"`
		GlobalSecondaryIndexUpdates []gsiUpdateJSON `json:"GlobalSecondaryIndexUpdates"`
		StreamSpecification         *struct {
			StreamEnabled  bool   `json:"StreamEnabled"`
			StreamViewType string `json:"StreamViewType"`
		} `json:"StreamSpecification"`
		TableClass                string `json:"TableClass"`
		DeletionProtectionEnabled *bool  `json:"DeletionProtectionEnabled"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	update := &dbdriver.TableUpdate{BillingMode: req.BillingMode, Indexes: indexUpdates(req.GlobalSecondaryIndexUpdates)}

	for _, d := range req.AttributeDefinitions {
		update.Attributes = append(update.Attributes, dbdriver.AttributeDef{Name: d.AttributeName, Type: d.AttributeType})
	}

	if pt := req.ProvisionedThroughput; pt != nil {
		update.Throughput = &dbdriver.Throughput{Read: pt.ReadCapacityUnits, Write: pt.WriteCapacityUnits}
	}

	if err := tableChecks(h.db).ValidateTableUpdate(r.Context(), req.TableName, update); err != nil {
		writeErr(w, err)
		return
	}

	if err := h.applyThroughput(r.Context(), req.TableName, req.BillingMode, req.ProvisionedThroughput); err != nil {
		writeErr(w, err)
		return
	}

	if err := h.applyIndexUpdates(
		r.Context(), req.TableName, req.GlobalSecondaryIndexUpdates, req.AttributeDefinitions); err != nil {
		writeErr(w, err)
		return
	}

	if req.StreamSpecification != nil {
		cfg := dbdriver.StreamConfig{Enabled: req.StreamSpecification.StreamEnabled, ViewType: req.StreamSpecification.StreamViewType}
		if err := h.db.UpdateStreamConfig(r.Context(), req.TableName, cfg); err != nil {
			writeErr(w, err)
			return
		}
	}

	if err := h.applyTableSettings(r.Context(), req.TableName, req.TableClass, req.DeletionProtectionEnabled); err != nil {
		writeErr(w, err)
		return
	}

	full, err := h.db.DescribeTable(r.Context(), req.TableName)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{"TableDescription": h.describeTableShape(full)})
}

// applyIndexUpdates applies an UpdateTable's GSI create/delete entries and then
// reconciles the table's attribute definitions to match the resulting index set,
// as a single step so the caller has one error path to handle.
func (h *Handler) applyIndexUpdates(
	ctx context.Context, table string, updates []gsiUpdateJSON, defs []attrDefJSON,
) error {
	if err := h.applyGSIUpdates(ctx, table, updates); err != nil {
		return err
	}

	return h.syncAttributeDefinitions(ctx, table, updates, defs)
}

// applyGSIUpdates applies every GlobalSecondaryIndexUpdates entry (each a GSI
// create or delete) on an UpdateTable request, stopping at the first failure.
func (h *Handler) applyGSIUpdates(ctx context.Context, table string, updates []gsiUpdateJSON) error {
	for i := range updates {
		if err := h.applyGSIUpdate(ctx, table, updates[i].Create, indexDeleteName(updates[i].Delete)); err != nil {
			return err
		}
	}

	return nil
}

// syncAttributeDefinitions reconciles the table's attribute definitions after
// GSI create/delete updates so DescribeTable surfaces exactly the attributes the
// table key and its surviving indexes reference, as real DynamoDB does. It is
// a no-op when the request touches neither indexes nor attribute definitions, or
// when the provider does not expose the capability.
func (h *Handler) syncAttributeDefinitions(
	ctx context.Context, table string, updates []gsiUpdateJSON, defs []attrDefJSON,
) error {
	if len(updates) == 0 && len(defs) == 0 {
		return nil
	}

	syncer, ok := h.db.(attributeDefinitionSyncer)
	if !ok {
		return nil
	}

	converted := make([]dbdriver.AttributeDef, 0, len(defs))
	for _, d := range defs {
		converted = append(converted, dbdriver.AttributeDef{Name: d.AttributeName, Type: d.AttributeType})
	}

	return syncer.SyncAttributeDefinitions(ctx, table, converted)
}

func indexDeleteName(del *struct {
	IndexName string `json:"IndexName"`
}) string {
	if del == nil {
		return ""
	}

	return del.IndexName
}

// applyThroughput applies a billing/throughput change when one was requested.
// A provider that does not expose the capability is a no-op (the change simply
// isn't modeled), so unrelated UpdateTable fields still succeed.
func (h *Handler) applyThroughput(ctx context.Context, table, billingMode string, pt *struct {
	ReadCapacityUnits  int64 `json:"ReadCapacityUnits"`
	WriteCapacityUnits int64 `json:"WriteCapacityUnits"`
}) error {
	if billingMode == "" && pt == nil {
		return nil
	}

	updater, ok := h.db.(throughputUpdater)
	if !ok {
		return nil
	}

	var rcu, wcu int64
	if pt != nil {
		rcu, wcu = pt.ReadCapacityUnits, pt.WriteCapacityUnits
	}

	return updater.UpdateThroughput(ctx, table, billingMode, rcu, wcu)
}

// applyTableSettings applies a table-class and/or deletion-protection change
// when one was requested. A field the request omits (an empty class, a nil
// protection pointer) is left untouched, so re-affirming an unrelated
// UpdateTable field never resets it. A provider that does not expose the
// capability is a no-op.
func (h *Handler) applyTableSettings(ctx context.Context, table, tableClass string, deletionProtection *bool) error {
	if tableClass == "" && deletionProtection == nil {
		return nil
	}

	updater, ok := h.db.(tableSettingsUpdater)
	if !ok {
		return nil
	}

	return updater.UpdateTableSettings(ctx, table, tableClass, deletionProtection)
}

func indexUpdates(updates []gsiUpdateJSON) []dbdriver.IndexUpdate {
	out := make([]dbdriver.IndexUpdate, 0, len(updates))

	for i := range updates {
		update := dbdriver.IndexUpdate{Delete: indexDeleteName(updates[i].Delete)}

		if create := updates[i].Create; create != nil {
			index := create.config()
			update.Create, update.Throughput = &index, create.throughput()
		}

		out = append(out, update)
	}

	return out
}

// attrDefJSON is one AttributeDefinitions entry on an UpdateTable request.
type attrDefJSON struct {
	AttributeName string `json:"AttributeName"`
	AttributeType string `json:"AttributeType"`
}

// gsiUpdateJSON is one GlobalSecondaryIndexUpdates entry: a GSI Create or Delete.
type gsiUpdateJSON struct {
	Create *secondaryIndexJSON `json:"Create,omitempty"`
	Delete *struct {
		IndexName string `json:"IndexName"`
	} `json:"Delete,omitempty"`
}

// applyGSIUpdate creates or deletes one GSI as part of an UpdateTable request.
func (h *Handler) applyGSIUpdate(ctx context.Context, table string, create *secondaryIndexJSON, deleteName string) error {
	if create != nil {
		_, err := h.db.CreateIndex(ctx, table, create.config())

		return err
	}

	if deleteName != "" {
		return h.db.DeleteIndex(ctx, table, deleteName)
	}

	return nil
}

// updateContinuousBackups handles UpdateContinuousBackups, toggling point-in-
// time recovery. Without it PITR can never be enabled and
// DescribeContinuousBackups always reports DISABLED.
func (h *Handler) updateContinuousBackups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableName                        string `json:"TableName"`
		PointInTimeRecoverySpecification struct {
			PointInTimeRecoveryEnabled bool `json:"PointInTimeRecoveryEnabled"`
		} `json:"PointInTimeRecoverySpecification"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if _, err := h.db.DescribeTable(r.Context(), req.TableName); err != nil {
		writeErr(w, err)
		return
	}

	enabled := req.PointInTimeRecoverySpecification.PointInTimeRecoveryEnabled

	if ctrl, ok := h.db.(pitrController); ok {
		if err := ctrl.SetPITR(r.Context(), req.TableName, enabled); err != nil {
			writeErr(w, err)
			return
		}
	}

	wire.WriteJSON(w, map[string]any{
		"ContinuousBackupsDescription": map[string]any{
			"ContinuousBackupsStatus":        statusEnabled,
			"PointInTimeRecoveryDescription": h.pitrRecoveryDescription(r.Context(), req.TableName, enabled),
		},
	})
}

// pitrEnabled reports whether point-in-time recovery is on for a table, via the
// optional pitrController capability. A provider without it reports disabled.
func (h *Handler) pitrEnabled(ctx context.Context, table string) bool {
	ctrl, ok := h.db.(pitrController)
	if !ok {
		return false
	}

	on, err := ctrl.GetPITR(ctx, table)

	return err == nil && on
}
