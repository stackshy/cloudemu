package firestore_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gcpfirestore "cloud.google.com/go/firestore"
	admin "cloud.google.com/go/firestore/apiv1/admin"
	"cloud.google.com/go/firestore/apiv1/admin/adminpb"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// newAdminTestServer starts a full GCP server with the Firestore driver (so both
// the admin and data-plane handlers are registered) and returns an admin REST
// client pointed at it.
func newAdminTestServer(t *testing.T) (*httptest.Server, *admin.FirestoreAdminClient) {
	t.Helper()

	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject, "rp"))
	srv := gcpserver.New(gcpserver.Drivers{Firestore: cloudP.Firestore, Operations: cloudP.Operations})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ctx := context.Background()

	client, err := admin.NewFirestoreAdminRESTClient(ctx,
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	)
	if err != nil {
		t.Fatalf("NewFirestoreAdminRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return ts, client
}

// TestSDKFirestoreAdminDatabaseLifecycle exercises the projects.databases surface
// end-to-end with the real firestore admin GAPIC client: create (LRO -> done),
// get, list, patch, and delete (with the delete-protection guard).
func TestSDKFirestoreAdminDatabaseLifecycle(t *testing.T) {
	_, client := newAdminTestServer(t)
	ctx := context.Background()

	op, err := client.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent:     "projects/p1",
		DatabaseId: "dbone",
		Database: &adminpb.Database{
			Type:       adminpb.Database_FIRESTORE_NATIVE,
			LocationId: "us-central1",
		},
	})
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	db, err := op.Wait(ctx)
	if err != nil {
		t.Fatalf("CreateDatabase Wait: %v", err)
	}

	if db.GetName() != "projects/p1/databases/dbone" {
		t.Errorf("name=%q", db.GetName())
	}

	if db.GetType() != adminpb.Database_FIRESTORE_NATIVE {
		t.Errorf("type=%v want FIRESTORE_NATIVE", db.GetType())
	}

	if db.GetLocationId() != "us-central1" {
		t.Errorf("locationId=%q", db.GetLocationId())
	}

	// Default concurrency + delete protection.
	if db.GetConcurrencyMode() != adminpb.Database_OPTIMISTIC {
		t.Errorf("concurrencyMode=%v", db.GetConcurrencyMode())
	}

	if db.GetDeleteProtectionState() != adminpb.Database_DELETE_PROTECTION_DISABLED {
		t.Errorf("deleteProtectionState=%v", db.GetDeleteProtectionState())
	}

	// Get.
	got, err := client.GetDatabase(ctx, &adminpb.GetDatabaseRequest{Name: "projects/p1/databases/dbone"})
	if err != nil {
		t.Fatalf("GetDatabase: %v", err)
	}

	if got.GetUid() == "" || got.GetUid() != db.GetUid() {
		t.Errorf("uid mismatch: get=%q create=%q", got.GetUid(), db.GetUid())
	}

	// An etag is a precondition. Masking it alone must preserve the revision.
	check, err := client.UpdateDatabase(ctx, &adminpb.UpdateDatabaseRequest{
		Database:   &adminpb.Database{Name: got.GetName(), Etag: got.GetEtag()},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"etag"}},
	})
	if err != nil {
		t.Fatalf("UpdateDatabase etag: %v", err)
	}

	unchanged, err := check.Wait(ctx)
	if err != nil {
		t.Fatalf("UpdateDatabase etag Wait: %v", err)
	}

	if unchanged.GetEtag() != got.GetEtag() || !unchanged.GetUpdateTime().AsTime().Equal(got.GetUpdateTime().AsTime()) {
		t.Errorf("etag-only patch changed revision from %q at %v to %q at %v",
			got.GetEtag(), got.GetUpdateTime(), unchanged.GetEtag(), unchanged.GetUpdateTime())
	}

	// List.
	list, err := client.ListDatabases(ctx, &adminpb.ListDatabasesRequest{Parent: "projects/p1"})
	if err != nil {
		t.Fatalf("ListDatabases: %v", err)
	}

	if len(list.GetDatabases()) != 1 || list.GetDatabases()[0].GetName() != "projects/p1/databases/dbone" {
		t.Fatalf("list=%v", list.GetDatabases())
	}

	// Patch: enable delete protection.
	patchDeleteProtection(t, client, adminpb.Database_DELETE_PROTECTION_ENABLED)

	// Delete is now blocked.
	if _, err := client.DeleteDatabase(ctx, &adminpb.DeleteDatabaseRequest{
		Name: "projects/p1/databases/dbone",
	}); err == nil {
		t.Fatal("DeleteDatabase should be blocked by delete protection")
	}

	// Disable protection, then delete succeeds.
	patchDeleteProtection(t, client, adminpb.Database_DELETE_PROTECTION_DISABLED)

	delOp, err := client.DeleteDatabase(ctx, &adminpb.DeleteDatabaseRequest{Name: "projects/p1/databases/dbone"})
	if err != nil {
		t.Fatalf("DeleteDatabase: %v", err)
	}

	if _, err := delOp.Wait(ctx); err != nil {
		t.Fatalf("DeleteDatabase Wait: %v", err)
	}

	if _, err := client.GetDatabase(ctx, &adminpb.GetDatabaseRequest{Name: "projects/p1/databases/dbone"}); err == nil {
		t.Fatal("GetDatabase after delete should 404")
	}
}

// patchDeleteProtection updates dbone's delete-protection state via UpdateDatabase.
func patchDeleteProtection(t *testing.T, client *admin.FirestoreAdminClient, state adminpb.Database_DeleteProtectionState) {
	t.Helper()

	ctx := context.Background()

	op, err := client.UpdateDatabase(ctx, &adminpb.UpdateDatabaseRequest{
		Database: &adminpb.Database{
			Name:                  "projects/p1/databases/dbone",
			DeleteProtectionState: state,
		},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"delete_protection_state"}},
	})
	if err != nil {
		t.Fatalf("UpdateDatabase: %v", err)
	}

	updated, err := op.Wait(ctx)
	if err != nil {
		t.Fatalf("UpdateDatabase Wait: %v", err)
	}

	if updated.GetDeleteProtectionState() != state {
		t.Errorf("deleteProtectionState=%v want %v", updated.GetDeleteProtectionState(), state)
	}
}

// TestSDKFirestoreAdminVersionRetention verifies the output-only retention
// fields track point-in-time recovery: 1 hour by default and 7 days once PITR is
// enabled, with earliestVersionTime never before createTime (matching real
// Firestore).
func TestSDKFirestoreAdminVersionRetention(t *testing.T) {
	_, client := newAdminTestServer(t)
	ctx := context.Background()

	const (
		oneHourSecs  = 3600
		sevenDaySecs = 604800
	)

	// PITR disabled -> 1 hour.
	op, err := client.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/rp", DatabaseId: "pitr-off",
		Database: &adminpb.Database{Type: adminpb.Database_FIRESTORE_NATIVE, LocationId: "nam5"},
	})
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	off, err := op.Wait(ctx)
	if err != nil {
		t.Fatalf("CreateDatabase Wait: %v", err)
	}

	if got := off.GetVersionRetentionPeriod().GetSeconds(); got != oneHourSecs {
		t.Errorf("PITR-disabled versionRetentionPeriod=%ds want %ds", got, oneHourSecs)
	}

	// earliestVersionTime must not precede createTime.
	if off.GetEarliestVersionTime().AsTime().Before(off.GetCreateTime().AsTime()) {
		t.Errorf("earliestVersionTime %v before createTime %v",
			off.GetEarliestVersionTime().AsTime(), off.GetCreateTime().AsTime())
	}

	// PITR enabled -> 7 days.
	op2, err := client.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/rp", DatabaseId: "pitr-on",
		Database: &adminpb.Database{
			Type:                          adminpb.Database_FIRESTORE_NATIVE,
			LocationId:                    "nam5",
			PointInTimeRecoveryEnablement: adminpb.Database_POINT_IN_TIME_RECOVERY_ENABLED,
		},
	})
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	on, err := op2.Wait(ctx)
	if err != nil {
		t.Fatalf("CreateDatabase Wait: %v", err)
	}

	if got := on.GetVersionRetentionPeriod().GetSeconds(); got != sevenDaySecs {
		t.Errorf("PITR-enabled versionRetentionPeriod=%ds want %ds", got, sevenDaySecs)
	}
}

// TestSDKFirestoreAdminAndDataPlaneCoexist proves the routing disambiguation:
// admin database ops and data-plane document ops both work on the SAME server.
func TestSDKFirestoreAdminAndDataPlaneCoexist(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects(testProject, "rp"))

	ctx := context.Background()
	// Data-plane driver needs the table pre-declared (mirrors the doc-id key).
	if err := cloudP.Firestore.CreateTable(ctx, dbdriver.TableConfig{Name: "cities", PartitionKey: "\x00id"}); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	srv := gcpserver.New(gcpserver.Drivers{Firestore: cloudP.Firestore})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	// Admin: create a database.
	adminClient, err := admin.NewFirestoreAdminRESTClient(ctx,
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("admin client: %v", err)
	}

	t.Cleanup(func() { _ = adminClient.Close() })

	op, err := adminClient.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/p1", DatabaseId: "dbone",
		Database: &adminpb.Database{Type: adminpb.Database_FIRESTORE_NATIVE, LocationId: "us-central1"},
	})
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	if _, err := op.Wait(ctx); err != nil {
		t.Fatalf("CreateDatabase Wait: %v", err)
	}

	// Data plane: create + read a document on the same server.
	docClient, err := gcpfirestore.NewRESTClient(ctx, "p1",
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatalf("doc client: %v", err)
	}

	t.Cleanup(func() { _ = docClient.Close() })

	docRef := docClient.Collection("cities").Doc("SF")
	if _, err := docRef.Set(ctx, map[string]any{"name": "San Francisco"}); err != nil {
		t.Fatalf("doc Set: %v", err)
	}

	snap, err := docRef.Get(ctx)
	if err != nil {
		t.Fatalf("doc Get: %v", err)
	}

	if snap.Data()["name"] != "San Francisco" {
		t.Errorf("doc name=%v", snap.Data()["name"])
	}

	// And the admin database is still gettable (data-plane traffic didn't shadow it).
	if _, err := adminClient.GetDatabase(ctx, &adminpb.GetDatabaseRequest{Name: "projects/p1/databases/dbone"}); err != nil {
		t.Fatalf("GetDatabase after doc ops: %v", err)
	}
}

// TestSDKFirestoreAdminIndexLifecycle exercises databases.indexes create (LRO) ->
// get/list/delete with the real admin client.
func TestSDKFirestoreAdminIndexLifecycle(t *testing.T) {
	_, client := newAdminTestServer(t)
	ctx := context.Background()

	// A database must exist for the index create.
	dbOp, err := client.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/p1", DatabaseId: "dbone",
		Database: &adminpb.Database{Type: adminpb.Database_FIRESTORE_NATIVE, LocationId: "us-central1"},
	})
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	if _, err := dbOp.Wait(ctx); err != nil {
		t.Fatalf("CreateDatabase Wait: %v", err)
	}

	idxOp, err := client.CreateIndex(ctx, &adminpb.CreateIndexRequest{
		Parent: "projects/p1/databases/dbone/collectionGroups/cities",
		Index: &adminpb.Index{
			QueryScope: adminpb.Index_COLLECTION,
			Fields: []*adminpb.Index_IndexField{
				{FieldPath: "name", ValueMode: &adminpb.Index_IndexField_Order_{Order: adminpb.Index_IndexField_ASCENDING}},
				{FieldPath: "pop", ValueMode: &adminpb.Index_IndexField_Order_{Order: adminpb.Index_IndexField_DESCENDING}},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}

	idx, err := idxOp.Wait(ctx)
	if err != nil {
		t.Fatalf("CreateIndex Wait: %v", err)
	}

	if idx.GetState() != adminpb.Index_READY {
		t.Errorf("index state=%v want READY", idx.GetState())
	}

	if len(idx.GetFields()) != 2 {
		t.Fatalf("index fields=%d want 2", len(idx.GetFields()))
	}

	// Get.
	got, err := client.GetIndex(ctx, &adminpb.GetIndexRequest{Name: idx.GetName()})
	if err != nil {
		t.Fatalf("GetIndex: %v", err)
	}

	if got.GetName() != idx.GetName() {
		t.Errorf("get name=%q want %q", got.GetName(), idx.GetName())
	}

	// List.
	it := client.ListIndexes(ctx, &adminpb.ListIndexesRequest{
		Parent: "projects/p1/databases/dbone/collectionGroups/cities",
	})

	first, err := it.Next()
	if err != nil {
		t.Fatalf("ListIndexes Next: %v", err)
	}

	if first.GetName() != idx.GetName() {
		t.Errorf("list name=%q want %q", first.GetName(), idx.GetName())
	}

	// Delete.
	if err := client.DeleteIndex(ctx, &adminpb.DeleteIndexRequest{Name: idx.GetName()}); err != nil {
		t.Fatalf("DeleteIndex: %v", err)
	}

	if _, err := client.GetIndex(ctx, &adminpb.GetIndexRequest{Name: idx.GetName()}); err == nil {
		t.Fatal("GetIndex after delete should 404")
	}
}

// TestSDKFirestoreAdminFieldLifecycle exercises the collectionGroups.fields
// surface with the real admin GAPIC client: patch (LRO -> done) sets an
// indexConfig + ttlConfig, get/list round-trip them, and a clearing patch
// reverts the field to the ancestor (__default__) config.
func TestSDKFirestoreAdminFieldLifecycle(t *testing.T) {
	_, client := newAdminTestServer(t)
	ctx := context.Background()

	dbOp, err := client.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/p1", DatabaseId: "dbone",
		Database: &adminpb.Database{Type: adminpb.Database_FIRESTORE_NATIVE, LocationId: "us-central1"},
	})
	if err != nil {
		t.Fatalf("CreateDatabase: %v", err)
	}

	if _, err := dbOp.Wait(ctx); err != nil {
		t.Fatalf("CreateDatabase Wait: %v", err)
	}

	name := "projects/p1/databases/dbone/collectionGroups/chatrooms/fields/basic"

	fieldOp, err := client.UpdateField(ctx, &adminpb.UpdateFieldRequest{
		Field: &adminpb.Field{
			Name: name,
			IndexConfig: &adminpb.Field_IndexConfig{
				Indexes: []*adminpb.Index{
					{
						QueryScope: adminpb.Index_COLLECTION,
						Fields: []*adminpb.Index_IndexField{{
							FieldPath: "basic",
							ValueMode: &adminpb.Index_IndexField_Order_{Order: adminpb.Index_IndexField_ASCENDING},
						}},
					},
					{
						QueryScope: adminpb.Index_COLLECTION,
						Fields: []*adminpb.Index_IndexField{{
							FieldPath: "basic",
							ValueMode: &adminpb.Index_IndexField_ArrayConfig_{ArrayConfig: adminpb.Index_IndexField_CONTAINS},
						}},
					},
				},
			},
			TtlConfig: &adminpb.Field_TtlConfig{},
		},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"index_config", "ttl_config"}},
	})
	if err != nil {
		t.Fatalf("UpdateField: %v", err)
	}

	fld, err := fieldOp.Wait(ctx)
	if err != nil {
		t.Fatalf("UpdateField Wait: %v", err)
	}

	if fld.GetName() != name {
		t.Errorf("field name=%q want %q", fld.GetName(), name)
	}

	assertFieldConfigured(t, fld)

	// Get round-trips the same config.
	got, err := client.GetField(ctx, &adminpb.GetFieldRequest{Name: name})
	if err != nil {
		t.Fatalf("GetField: %v", err)
	}

	assertFieldConfigured(t, got)

	// List returns the explicitly configured field.
	it := client.ListFields(ctx, &adminpb.ListFieldsRequest{
		Parent: "projects/p1/databases/dbone/collectionGroups/chatrooms",
	})

	first, err := it.Next()
	if err != nil {
		t.Fatalf("ListFields Next: %v", err)
	}

	if first.GetName() != name {
		t.Errorf("list name=%q want %q", first.GetName(), name)
	}

	// Clearing patch (terraform delete): empty indexConfig reverts to ancestor.
	clearOp, err := client.UpdateField(ctx, &adminpb.UpdateFieldRequest{
		Field:      &adminpb.Field{Name: name, IndexConfig: &adminpb.Field_IndexConfig{}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"index_config"}},
	})
	if err != nil {
		t.Fatalf("UpdateField clear: %v", err)
	}

	cleared, err := clearOp.Wait(ctx)
	if err != nil {
		t.Fatalf("UpdateField clear Wait: %v", err)
	}

	if len(cleared.GetIndexConfig().GetIndexes()) != 0 {
		t.Errorf("cleared indexes=%d want 0", len(cleared.GetIndexConfig().GetIndexes()))
	}
}

// assertFieldConfigured checks a field carries the two-index config + active TTL
// set by TestSDKFirestoreAdminFieldLifecycle.
func assertFieldConfigured(t *testing.T, fld *adminpb.Field) {
	t.Helper()

	idxs := fld.GetIndexConfig().GetIndexes()
	if len(idxs) != 2 {
		t.Fatalf("indexConfig indexes=%d want 2", len(idxs))
	}

	if idxs[0].GetQueryScope() != adminpb.Index_COLLECTION {
		t.Errorf("index[0] queryScope=%v want COLLECTION", idxs[0].GetQueryScope())
	}

	if idxs[0].GetFields()[0].GetOrder() != adminpb.Index_IndexField_ASCENDING {
		t.Errorf("index[0] order=%v want ASCENDING", idxs[0].GetFields()[0].GetOrder())
	}

	if idxs[1].GetFields()[0].GetArrayConfig() != adminpb.Index_IndexField_CONTAINS {
		t.Errorf("index[1] arrayConfig=%v want CONTAINS", idxs[1].GetFields()[0].GetArrayConfig())
	}

	if fld.GetTtlConfig().GetState() != adminpb.Field_TtlConfig_ACTIVE {
		t.Errorf("ttlConfig state=%v want ACTIVE", fld.GetTtlConfig().GetState())
	}
}

// TestSDKFirestoreAdminListOperations checks GET .../databases/{db}/operations
// (projects.databases.operations.list): returns 200 with the database's LROs,
// scopes results to the requested database, and rejects non-GET methods.
func TestSDKFirestoreAdminListOperations(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	// Create two databases so each database's operations list must be isolated.
	expectREST(t, ts, http.MethodPost, "/v1/projects/opproj/databases?databaseId=dbone",
		`{"locationId":"us-central1"}`, http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodPatch, "/v1/projects/opproj/databases/dbone?updateMask=deleteProtectionState",
		`{"deleteProtectionState":"DELETE_PROTECTION_ENABLED"}`, http.StatusOK, `"done":true`)
	expectREST(t, ts, http.MethodPost, "/v1/projects/opproj/databases?databaseId=dbtwo",
		`{"locationId":"us-central1"}`, http.StatusOK, `"done":true`)

	// Without a filter only running and failed operations are listed, and
	// these have all succeeded.
	code, body := rest(t, ts, http.MethodGet, "/v1/projects/opproj/databases/dbone/operations", "")
	if code != http.StatusOK || strings.Contains(body, "/operations/") {
		t.Fatalf("unfiltered list status=%d body=%s", code, body)
	}

	expectREST(t, ts, http.MethodGet, "/v1/projects/opproj/databases/dbone/operations?returnPartialSuccess=true", "",
		http.StatusNotImplemented, "UNIMPLEMENTED")

	code, body = rest(t, ts, http.MethodGet, "/v1/projects/opproj/databases/dbone/operations?filter=done:true", "")
	if code != http.StatusOK {
		t.Fatalf("GET operations status=%d want 200: %s", code, body)
	}

	var list struct {
		Operations []struct {
			Name string `json:"name"`
			Done bool   `json:"done"`
		} `json:"operations"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("decode operations list: %v (body=%s)", err, body)
	}

	if len(list.Operations) != 2 {
		t.Fatalf("len(operations)=%d want 2: %s", len(list.Operations), body)
	}

	for _, op := range list.Operations {
		if !strings.HasPrefix(op.Name, "projects/opproj/databases/dbone/operations/") {
			t.Errorf("unexpected operation name %q", op.Name)
		}

		if !op.Done {
			t.Errorf("operation %q done=false want true", op.Name)
		}
	}

	// Non-GET on the operations collection is rejected.
	expectREST(t, ts, http.MethodPost, "/v1/projects/opproj/databases/dbone/operations", `{}`,
		http.StatusMethodNotAllowed, "method not allowed")
}

// TestSDKFirestoreAdminUpdateMaskValidation checks that databases.patch and
// collectionGroups.fields.patch normalize snake_case FieldMask paths and reject
// unknown or immutable paths with 400 INVALID_ARGUMENT without mutating state.
func TestSDKFirestoreAdminUpdateMaskValidation(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	const dbPath = "/v1/projects/maskproj/databases/dbone"

	expectREST(t, ts, http.MethodPost, "/v1/projects/maskproj/databases?databaseId=dbone",
		`{"locationId":"us-central1"}`, http.StatusOK, `"done":true`)

	// Unknown mask paths on databases.patch fail with 400 "invalid updateMask path".
	for _, mask := range []string{"bogusField", "bogusField.kmsKeyName", "delete_protection_state,bogus"} {
		out := expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask="+mask,
			`{"deleteProtectionState":"DELETE_PROTECTION_ENABLED"}`,
			http.StatusBadRequest, "INVALID_ARGUMENT")
		if !strings.Contains(out, "invalid updateMask path") {
			t.Errorf("mask=%q expected invalid updateMask path message, got %s", mask, out)
		}
	}

	// Known output-only and immutable schema fields fail with 400, explaining
	// why they cannot be updated rather than claiming the path does not exist.
	for _, mask := range []string{
		"locationId", "location_id", "databaseEdition", "database_edition",
		"tags", "cmekConfig", "cmek_config", "cmekConfig.kmsKeyName", "cmek_config.kms_key_name",
		"uid", "createTime", "create_time",
		"updateTime", "update_time", "deleteTime", "delete_time",
		"versionRetentionPeriod", "version_retention_period",
		"earliestVersionTime", "earliest_version_time",
		"keyPrefix", "key_prefix", "previousId", "previous_id",
		"sourceInfo", "source_info", "freeTier", "free_tier",
	} {
		out := expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask="+mask,
			`{"deleteProtectionState":"DELETE_PROTECTION_ENABLED"}`,
			http.StatusBadRequest, "INVALID_ARGUMENT")
		if strings.Contains(out, "invalid updateMask path") {
			t.Errorf("mask=%q should not say invalid updateMask path: %s", mask, out)
		}

		if !strings.Contains(out, "cannot update field") {
			t.Errorf("mask=%q expected cannot update field message, got %s", mask, out)
		}
	}

	// Database must remain unchanged after rejected patches.
	expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, `"deleteProtectionState":"DELETE_PROTECTION_DISABLED"`)

	// etag in updateMask is accepted without failing as an invalid path and
	// changes nothing by itself.
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=etag",
		`{}`, http.StatusOK, `"deleteProtectionState":"DELETE_PROTECTION_DISABLED"`)

	// The URL already names the database, so a mask with name does not need the
	// name in the body. A different name in the body is still refused.
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=name,type",
		`{"type":"DATASTORE_MODE"}`, http.StatusOK, `"type":"DATASTORE_MODE"`)
	expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, `"type":"DATASTORE_MODE"`)
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=name",
		`{"name":"projects/maskproj/databases/other"}`, http.StatusBadRequest, `cannot update field \"name\"`)

	// Valid snake_case mask path is honored on databases.patch.
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=delete_protection_state",
		`{"deleteProtectionState":"DELETE_PROTECTION_ENABLED"}`,
		http.StatusOK, `"deleteProtectionState":"DELETE_PROTECTION_ENABLED"`)

	// Valid snake_case mask path on collectionGroups.fields.patch is honored,
	// while unknown paths fail as invalid and name fails as not updatable.
	const fieldPath = dbPath + "/collectionGroups/chatrooms/fields/ttlField"

	for _, mask := range []string{"bogusField", "ttl_config,bogus"} {
		out := expectREST(t, ts, http.MethodPatch, fieldPath+"?updateMask="+mask,
			`{"ttlConfig":{}}`, http.StatusBadRequest, "INVALID_ARGUMENT")
		if !strings.Contains(out, "invalid updateMask path") {
			t.Errorf("field mask=%q expected invalid updateMask path message, got %s", mask, out)
		}
	}

	nameOut := expectREST(t, ts, http.MethodPatch, fieldPath+"?updateMask=name",
		`{"ttlConfig":{}}`, http.StatusBadRequest, "INVALID_ARGUMENT")
	if strings.Contains(nameOut, "invalid updateMask path") || !strings.Contains(nameOut, "cannot update field") {
		t.Errorf("field mask=name expected cannot update field message, got %s", nameOut)
	}

	expectREST(t, ts, http.MethodPatch, fieldPath+"?updateMask=ttl_config",
		`{"ttlConfig":{}}`, http.StatusOK, `"ttlConfig":{"state":"ACTIVE"}`)
}

// TestSDKFirestoreAdminDatabasePatchEtagAndType checks that databases.patch
// rejects a mismatched etag, and a type change on a database that holds
// documents, with 400 FAILED_PRECONDITION without mutating the stored database.
// An empty database may change type.
func TestSDKFirestoreAdminDatabasePatchEtagAndType(t *testing.T) {
	ts := newParityServer(t)

	const dbPath = "/v1/projects/etagproj/databases/dbone"

	created := expectREST(t, ts, http.MethodPost, "/v1/projects/etagproj/databases?databaseId=dbone",
		`{"locationId":"us-central1","type":"FIRESTORE_NATIVE"}`, http.StatusOK, `"done":true`)

	var op struct {
		Response struct {
			Etag string `json:"etag"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(created), &op); err != nil {
		t.Fatalf("decode create op: %v", err)
	}

	if op.Response.Etag == "" {
		t.Fatal("create returned empty etag")
	}

	// Wrong etag must fail with 400 FAILED_PRECONDITION and leave state untouched.
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=deleteProtectionState",
		`{"etag":"wrong","deleteProtectionState":"DELETE_PROTECTION_ENABLED"}`,
		http.StatusBadRequest, "FAILED_PRECONDITION")
	expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, `"deleteProtectionState":"DELETE_PROTECTION_DISABLED"`)

	// Matching etag succeeds and updates state.
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=deleteProtectionState",
		`{"etag":"`+op.Response.Etag+`","deleteProtectionState":"DELETE_PROTECTION_ENABLED"}`,
		http.StatusOK, `"deleteProtectionState":"DELETE_PROTECTION_ENABLED"`)

	// Wrong etag together with a type change fails and leaves type untouched.
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=type",
		`{"etag":"wrong","type":"DATASTORE_MODE"}`,
		http.StatusBadRequest, "FAILED_PRECONDITION")
	expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, `"type":"FIRESTORE_NATIVE"`)

	// An empty database may switch type and back.
	for _, typ := range []string{"DATASTORE_MODE", "FIRESTORE_NATIVE"} {
		expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=type",
			`{"type":"`+typ+`"}`, http.StatusOK, `"type":"`+typ+`"`)
		expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, `"type":"`+typ+`"`)
	}

	// Once the database holds a document, a type change fails.
	expectREST(t, ts, http.MethodPost, dbPath+"/documents/cities?documentId=sf", `{}`, http.StatusOK, "createTime")
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=type",
		`{"type":"DATASTORE_MODE"}`, http.StatusBadRequest, "FAILED_PRECONDITION")
	expectREST(t, ts, http.MethodPatch, dbPath,
		`{"type":"DATASTORE_MODE"}`, http.StatusBadRequest, "FAILED_PRECONDITION")
	expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, `"type":"FIRESTORE_NATIVE"`)

	// Patching type with the unchanged value is accepted as a no-op.
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=type",
		`{"type":"FIRESTORE_NATIVE"}`, http.StatusOK, `"type":"FIRESTORE_NATIVE"`)

	// After deletion, gcloud includes the unchanged name in the type mask.
	expectREST(t, ts, http.MethodDelete, dbPath+"/documents/cities/sf", "", http.StatusOK, "")
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=name,type",
		`{"name":"projects/etagproj/databases/other","type":"DATASTORE_MODE"}`, http.StatusBadRequest, "INVALID_ARGUMENT")
	expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, `"type":"FIRESTORE_NATIVE"`)
	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=name,type",
		`{"name":"projects/etagproj/databases/dbone","type":"DATASTORE_MODE"}`, http.StatusOK, `"type":"DATASTORE_MODE"`)
	expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, `"type":"DATASTORE_MODE"`)
}

// TestSDKFirestoreAdminAccessModes checks that the data access and realtime
// update modes, which gcloud sets through databases.patch, are stored and
// returned, by enum name and by the integer the Go SDK sends.
func TestSDKFirestoreAdminAccessModes(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	const dbPath = "/v1/projects/modeproj/databases/dbone"

	created := expectREST(t, ts, http.MethodPost, "/v1/projects/modeproj/databases?databaseId=dbone",
		`{"locationId":"us-central1","realtimeUpdatesMode":"REALTIME_UPDATES_MODE_ENABLED"}`,
		http.StatusOK, `"realtimeUpdatesMode":"REALTIME_UPDATES_MODE_ENABLED"`)
	if strings.Contains(created, "DataAccessMode") {
		t.Errorf("unset data access modes should be omitted: %s", created)
	}

	for _, tc := range []struct{ mask, body, want string }{
		{"realtimeUpdatesMode", `{"realtimeUpdatesMode":2}`, `"realtimeUpdatesMode":"REALTIME_UPDATES_MODE_DISABLED"`},
		{
			"firestore_data_access_mode", `{"firestoreDataAccessMode":"DATA_ACCESS_MODE_ENABLED"}`,
			`"firestoreDataAccessMode":"DATA_ACCESS_MODE_ENABLED"`,
		},
		{
			"mongodbCompatibleDataAccessMode", `{"mongodbCompatibleDataAccessMode":"DATA_ACCESS_MODE_DISABLED"}`,
			`"mongodbCompatibleDataAccessMode":"DATA_ACCESS_MODE_DISABLED"`,
		},
	} {
		expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask="+tc.mask, tc.body, http.StatusOK, tc.want)
		expectREST(t, ts, http.MethodGet, dbPath, "", http.StatusOK, tc.want)
	}

	expectREST(t, ts, http.MethodPatch, dbPath+"?updateMask=realtimeUpdatesMode",
		`{"realtimeUpdatesMode":"BOGUS"}`, http.StatusBadRequest, "BOGUS")
}

// TestSDKFirestoreAdminPatchMissingDatabaseMessage checks that patching a
// missing database returns a 404 naming the requested database id.
func TestSDKFirestoreAdminPatchMissingDatabaseMessage(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	expectREST(t, ts, http.MethodPatch, "/v1/projects/missproj/databases/does-not-exist-b12",
		`{}`, http.StatusNotFound, `database \"does-not-exist-b12\" not found`)
}

// TestSDKFirestoreAdminCreateDatabaseValidation checks that databases.create
// enforces the Firestore databaseId format (or "(default)"), rejects UUID-like
// IDs, and requires locationId.
func TestSDKFirestoreAdminCreateDatabaseValidation(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	invalidIDs := []string{
		"BAD_ID!!",
		"ab",
		"abc",
		"1abc",
		"abc-",
		"a" + strings.Repeat("b", 63),
		"abcdef12-3456-7890-abcd-ef1234567890",
	}

	for _, id := range invalidIDs {
		expectREST(t, ts, http.MethodPost, "/v1/projects/valproj/databases?databaseId="+id,
			`{"locationId":"us-central1"}`, http.StatusBadRequest, "INVALID_ARGUMENT")
	}

	// Missing or blank locationId must be rejected even for a valid databaseId.
	for _, body := range []string{`{}`, `{"locationId":"   "}`} {
		expectREST(t, ts, http.MethodPost, "/v1/projects/valproj/databases?databaseId=good-db",
			body, http.StatusBadRequest, "locationId is required")
	}

	// Valid boundary IDs with locationId succeed.
	validIDs := []string{
		"(default)",
		"abcd",
		"a1-b",
		"a" + strings.Repeat("b", 61) + "9",
	}

	for _, id := range validIDs {
		expectREST(t, ts, http.MethodPost, "/v1/projects/valproj/databases?databaseId="+id,
			`{"locationId":"us-central1"}`, http.StatusOK, `"done":true`)
	}
}

// TestSDKFirestoreOmitEmptyRepeatedFields verifies proto3 JSON behavior: empty
// repeated fields are omitted rather than emitted as JSON null.
func TestSDKFirestoreOmitEmptyRepeatedFields(t *testing.T) {
	ts := newParityServer(t)

	const base = "/v1/projects/emptyproj/databases"

	for _, tc := range []struct {
		name, method, path, body, forbidden string
	}{
		{"databases", http.MethodGet, base, "", "databases"},
		{"indexes", http.MethodGet, base + "/(default)/collectionGroups/empty-cg/indexes", "", "indexes"},
		{"fields", http.MethodGet, base + "/(default)/collectionGroups/empty-cg/fields", "", "fields"},
		{"operations", http.MethodGet, base + "/(default)/operations", "", "operations"},
		{"collectionIds", http.MethodPost, base + "/(default)/documents:listCollectionIds", `{}`, "collectionIds"},
		{"commit", http.MethodPost, base + "/(default)/documents:commit", `{"writes":[]}`, "writeResults"},
		{"batchWrite", http.MethodPost, base + "/(default)/documents:batchWrite", `{"writes":[]}`, "writeResults"},
		{"export", http.MethodPost, base + "/(default):exportDocuments",
			`{"outputUriPrefix":"gs://exports/empty-run"}`, "collectionIds"},
	} {
		out := expectREST(t, ts, tc.method, tc.path, tc.body, http.StatusOK, "")
		if strings.Contains(out, "null") {
			t.Errorf("%s emitted JSON null: %s", tc.name, out)
		}

		if strings.Contains(out, `"`+tc.forbidden+`"`) {
			t.Errorf("%s should omit empty %q field: %s", tc.name, tc.forbidden, out)
		}
	}
}

// TestFirestoreAdminFieldConfigMustBeObject checks that fields.patch rejects a
// ttlConfig or indexConfig that is not a JSON object, whatever the mask names,
// and leaves the field alone, while an object and null still set and clear it.
func TestFirestoreAdminFieldConfigMustBeObject(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	const field = "/v1/projects/p1/databases/(default)/collectionGroups/c/fields/exp"

	for _, tc := range []struct{ mask, body, want string }{
		{"ttlConfig", `{"ttlConfig":"not-an-object"}`, `'field.ttlConfig' (google.firestore.admin.v1.Field.TtlConfig), \"not-an-object\"`},
		{"ttlConfig", `{"ttlConfig":true}`, "field.ttlConfig"},
		{"ttlConfig", `{"ttlConfig":[]}`, "field.ttlConfig"},
		{"indexConfig", `{"indexConfig":{},"ttlConfig":7}`, "field.ttlConfig"},
		{"indexConfig", `{"indexConfig":"x"}`, "field.indexConfig"},
	} {
		out := expectREST(t, ts, http.MethodPatch, field+"?updateMask="+tc.mask, tc.body, http.StatusBadRequest, "INVALID_ARGUMENT")
		if !strings.Contains(out, tc.want) {
			t.Errorf("PATCH %s: %s does not contain %s", tc.body, out, tc.want)
		}
	}

	if out := expectREST(t, ts, http.MethodGet, field, "", http.StatusOK, ""); strings.Contains(out, "ttlConfig") {
		t.Errorf("rejected patches turned TTL on: %s", out)
	}

	expectREST(t, ts, http.MethodPatch, field+"?updateMask=ttlConfig", `{"ttlConfig":{}}`, http.StatusOK, `"state":"ACTIVE"`)

	if out := expectREST(t, ts, http.MethodPatch, field+"?updateMask=ttlConfig", `{"ttlConfig":null}`, http.StatusOK, ""); strings.Contains(out, "ttlConfig") {
		t.Errorf("null ttlConfig did not turn TTL off: %s", out)
	}
}

const indexTestPath = "/v1/projects/p1/databases/(default)/collectionGroups/c/indexes"

// TestFirestoreAdminCreateIndexRejectsInvalid checks the composite index rules
// of google.firestore.admin.v1.Index: 2 to 100 fields, a path for each field
// and one value mode per field.
func TestFirestoreAdminCreateIndexRejectsInvalid(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	many := strings.TrimSuffix(strings.Repeat(`{"fieldPath":"f","order":"ASCENDING"},`, 101), ",")

	for _, tc := range []struct{ body, want string }{
		{`{}`, "got 0"},
		{`{"fields":[]}`, "got 0"},
		{`{"fields":[` + many + `]}`, "got 101"},
		{`{"fields":[{"fieldPath":"a","order":"ASCENDING"}]}`, "single field index controls"},
		{`{"fields":[{"fieldPath":"a","order":"ASCENDING"}],"density":"SPARSE_ALL"}`, "single field index controls"},
		{`{"fields":[{"fieldPath":"","order":"ASCENDING"},{"fieldPath":"b","order":"ASCENDING"}]}`, "index.fields[0].fieldPath"},
		{`{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"order":"ASCENDING"}]}`, "index.fields[1].fieldPath"},
		{`{"fields":[{"fieldPath":"tags","order":"ASCENDING","arrayConfig":"CONTAINS"}]}`, "Cannot set 'arrayConfig'"},
		{
			`{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"v","order":"ASCENDING","vectorConfig":{"dimension":3,"flat":{}}}]}`,
			"index.fields[1]",
		},
	} {
		out := expectREST(t, ts, http.MethodPost, indexTestPath, tc.body, http.StatusBadRequest, "INVALID_ARGUMENT")
		if !strings.Contains(out, tc.want) {
			t.Errorf("POST %.120s: %s does not contain %s", tc.body, out, tc.want)
		}
	}

	if out := expectREST(t, ts, http.MethodGet, indexTestPath, "", http.StatusOK, ""); strings.Contains(out, "indexes") {
		t.Errorf("rejected indexes were stored: %s", out)
	}
}

// TestFirestoreAdminCreateIndexDuplicate checks that an index with the same
// definition as an existing one is refused, also when only the implied last
// __name__ field or a default (null or false) is spelled out, and that the
// remaining forms Google documents, including one-field ones, are accepted.
func TestFirestoreAdminCreateIndexDuplicate(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	const first = `{"queryScope":"COLLECTION","fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`

	expectREST(t, ts, http.MethodPost, indexTestPath, first, http.StatusOK, `"done":true`)

	for _, body := range []string{
		first,
		// A JSON null is an unset field.
		`{"queryScope":null,"apiScope":null,"fields":[{"fieldPath":"a","order":"ASCENDING","arrayConfig":null},{"fieldPath":"b","order":"DESCENDING"}]}`,
		`{"queryScope":1,"apiScope":0,"fields":[{"fieldPath":"a","order":1},{"fieldPath":"b","order":2}]}`,
		`{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"},{"fieldPath":"__name__","order":"DESCENDING"}]}`,
		`{"density":null,"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`,
		`{"multikey":false,"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`,
		`{"unique":false,"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`,
		`{"multikey":null,"unique":null,"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`,
	} {
		expectREST(t, ts, http.MethodPost, indexTestPath, body, http.StatusConflict, "ALREADY_EXISTS")
	}

	for _, body := range []string{
		`{"queryScope":"COLLECTION_GROUP","fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`,
		`{"fields":[{"fieldPath":"b","order":"DESCENDING"},{"fieldPath":"a","order":"ASCENDING"}]}`,
		`{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"},{"fieldPath":"__name__","order":"ASCENDING"}]}`,
		`{"fields":[{"fieldPath":"__name__","order":"DESCENDING"}]}`,
		`{"fields":[{"fieldPath":"v","vectorConfig":{"dimension":3,"flat":{}}}]}`,
		`{"fields":[{"fieldPath":"v","vectorConfig":{"dimension":4,"flat":{}}}]}`,
		`{"apiScope":"MONGODB_COMPATIBLE_API","fields":[{"fieldPath":"a","order":"ASCENDING"}]}`,
		`{"unique":true,"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`,
		`{"apiScope":"MONGODB_COMPATIBLE_API","multikey":true,"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`,
		`{"density":"SPARSE_ANY","fields":[{"fieldPath":"a","order":"ASCENDING"}]}`,
	} {
		expectREST(t, ts, http.MethodPost, indexTestPath, body, http.StatusOK, `"done":true`)
	}

	// A null density is an unset one, also for the first index of a definition.
	expectREST(t, ts, http.MethodPost, strings.Replace(indexTestPath, "/c/", "/e/", 1),
		`{"density":null,"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"DESCENDING"}]}`, http.StatusOK, `"done":true`)

	// The same definition in another collection group is another index.
	expectREST(t, ts, http.MethodPost, strings.Replace(indexTestPath, "/c/", "/d/", 1), first, http.StatusOK, `"done":true`)
}

// TestFirestoreAdminCreateIndexConcurrentDuplicate checks that only one of
// several simultaneous creates of the same index succeeds.
func TestFirestoreAdminCreateIndexConcurrentDuplicate(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	const (
		calls = 8
		body  = `{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"ASCENDING"}]}`
	)

	codes := make(chan int, calls)

	for range calls {
		go func() {
			resp, err := ts.Client().Post(ts.URL+indexTestPath, "application/json", strings.NewReader(body))
			if err != nil {
				codes <- 0
				return
			}

			_ = resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}

	got := map[int]int{}
	for range calls {
		got[<-codes]++
	}

	if got[http.StatusOK] != 1 || got[http.StatusConflict] != calls-1 {
		t.Errorf("status counts = %v, want one 200 and %d 409", got, calls-1)
	}
}

// listNames follows nextPageToken from path and returns the last name segment
// of every item under key, one slice per page.
func listNames(t *testing.T, ts *httptest.Server, path, key string) [][]string {
	t.Helper()

	var pages [][]string

	token := ""

	for {
		out := expectREST(t, ts, http.MethodGet, path+"&pageToken="+token, "", http.StatusOK, "")

		var resp map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("decode %s: %v", out, err)
		}

		var items []struct{ Name string }
		if raw, ok := resp[key]; ok {
			if err := json.Unmarshal(raw, &items); err != nil {
				t.Fatalf("decode %s: %v", raw, err)
			}
		}

		var page []string
		for _, it := range items {
			page = append(page, it.Name[strings.LastIndex(it.Name, "/")+1:])
		}

		pages = append(pages, page)
		token = ""

		if raw, ok := resp["nextPageToken"]; ok {
			if err := json.Unmarshal(raw, &token); err != nil {
				t.Fatalf("decode %s: %v", raw, err)
			}
		}

		if token == "" {
			return pages
		}
	}
}

// TestFirestoreAdminListPaging checks that the index, field and operation lists
// return pageSize results at a time, each result once.
func TestFirestoreAdminListPaging(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	const db = "/v1/projects/p1/databases/(default)"

	for _, name := range []string{"e3", "e1", "e2"} {
		expectREST(t, ts, http.MethodPatch, db+"/collectionGroups/g/fields/"+name, `{"ttlConfig":{}}`, http.StatusOK, "")
		expectREST(t, ts, http.MethodPost, db+"/collectionGroups/g/indexes",
			`{"fields":[{"fieldPath":"`+name+`","order":"ASCENDING"},{"fieldPath":"z","order":"ASCENDING"}]}`, http.StatusOK, "")
	}

	for path, tc := range map[string]struct {
		key   string
		total int
	}{
		db + "/collectionGroups/g/fields":   {"fields", 3},
		db + "/collectionGroups/-/indexes":  {"indexes", 3},
		db + "/operations?filter=done:true": {"operations", 6},
	} {
		base, _, filtered := strings.Cut(path, "?")
		sep := "?"
		if filtered {
			sep = "&"
		}

		pages := listNames(t, ts, path+sep+"pageSize=2", tc.key)
		seen := map[string]bool{}

		for i, page := range pages {
			if want := min(2, tc.total-2*i); len(page) != want {
				t.Errorf("%s page %d = %v, want %d results", path, i, page, want)
			}

			for _, name := range page {
				seen[name] = true
			}
		}

		if len(seen) != tc.total {
			t.Errorf("%s returned %d distinct results over %v, want %d", path, len(seen), pages, tc.total)
		}

		if all := listNames(t, ts, path+sep+"pageSize=0", tc.key); len(all) != 1 || len(all[0]) != tc.total {
			t.Errorf("%s without a page size = %v, want one page of %d", path, all, tc.total)
		}

		for query, want := range map[string]string{
			"pageSize=-1": "pageSize", "pageSize=x": "pageSize", "pageToken=bogus!": "pageToken",
			"filter=bogus:1": "filter", "filter=(": "filter",
		} {
			out := expectREST(t, ts, http.MethodGet, base+"?"+query, "", http.StatusBadRequest, "INVALID_ARGUMENT")
			if !strings.Contains(out, want) {
				t.Errorf("GET %s?%s: %s does not name %s", base, query, out, want)
			}
		}
	}
}

// TestFirestoreAdminListFilter checks the filters gcloud sends: "ttlConfig:*"
// (fields ttls list), "indexConfig.usesAncestorConfig:false" (indexes fields
// list), both over the "-" collection group, and operation filters.
func TestFirestoreAdminListFilter(t *testing.T) {
	ts, _ := newAdminTestServer(t)

	const db = "/v1/projects/p1/databases/(default)"

	expectREST(t, ts, http.MethodPatch, db+"/collectionGroups/g/fields/ttl", `{"ttlConfig":{}}`, http.StatusOK, "")
	expectREST(t, ts, http.MethodPatch, db+"/collectionGroups/h/fields/idx", `{"indexConfig":{"indexes":[]}}`, http.StatusOK, "")
	expectREST(t, ts, http.MethodPost, db+"/collectionGroups/g/indexes",
		`{"fields":[{"fieldPath":"a","order":"ASCENDING"},{"fieldPath":"b","order":"ASCENDING"}]}`, http.StatusOK, "")

	for _, tc := range []struct {
		path, key string
		want      int
	}{
		{"/collectionGroups/-/fields?", "fields", 2},
		{"/collectionGroups/g/fields?", "fields", 1},
		{"/collectionGroups/-/fields?filter=ttlConfig:*", "fields", 1},
		{"/collectionGroups/h/fields?filter=ttlConfig:*", "fields", 0},
		{"/collectionGroups/-/fields?filter=indexConfig.usesAncestorConfig:false", "fields", 1},
		{"/collectionGroups/-/indexes?filter=queryScope=COLLECTION", "indexes", 1},
		{"/collectionGroups/-/indexes?filter=queryScope=COLLECTION_GROUP", "indexes", 0},
		{"/operations?filter=done:true", "operations", 3},
		{"/operations?filter=done=false", "operations", 0},
	} {
		if got := listNames(t, ts, db+tc.path, tc.key); len(got) != 1 || len(got[0]) != tc.want {
			t.Errorf("GET %s = %v, want %d results", tc.path, got, tc.want)
		}
	}
}
