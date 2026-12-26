package tablestorage_test

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// tableClient serves p in process and returns an aztables service client on it.
func tableClient(t *testing.T, p *azure.Provider) *aztables.ServiceClient {
	t.Helper()

	ts := httptest.NewServer(azureserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := aztables.NewServiceClientWithNoCredential(ts.URL+"/", &aztables.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatalf("NewServiceClientWithNoCredential: %v", err)
	}

	return svc
}

func sdkEntity(t *testing.T, c *aztables.Client) (etag azcore.ETag, props map[string]any) {
	t.Helper()

	got, err := c.GetEntity(t.Context(), "org", "alice", nil)
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}

	if err := json.Unmarshal(got.Value, &props); err != nil {
		t.Fatalf("unmarshal entity: %v", err)
	}

	delete(props, "odata.metadata") // names the server's port

	return got.ETag, props
}

// TestAztablesEntityAfterRestore writes an entity through the real aztables
// client, carries the provider's state into a fresh provider behind a fresh
// server, and reads it there: the same properties, Timestamp and ETag, and the
// ETag still guards an update.
func TestAztablesEntityAfterRestore(t *testing.T) {
	src, dst := cloudemu.NewAzure(), cloudemu.NewAzure()

	before := tableClient(t, src)
	if _, err := before.CreateTable(t.Context(), "people", nil); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	entity, err := json.Marshal(aztables.EDMEntity{
		Entity: aztables.Entity{PartitionKey: "org", RowKey: "alice"},
		Properties: map[string]any{
			"Email": "alice@example.com", "Age": int32(30), "Visits": aztables.EDMInt64(9007199254740993), "Active": true,
		},
	})
	if err != nil {
		t.Fatalf("marshal entity: %v", err)
	}

	if _, err := before.NewClient("people").AddEntity(t.Context(), entity, nil); err != nil {
		t.Fatalf("AddEntity: %v", err)
	}

	wantETag, want := sdkEntity(t, before.NewClient("people"))
	if want["Visits"] != "9007199254740993" {
		t.Fatalf("Visits = %v before the restore, want 9007199254740993", want["Visits"])
	}

	if err := snapshottest.Copy(t.Context(), src, dst); err != nil {
		t.Fatalf("copy state: %v", err)
	}

	after := tableClient(t, dst).NewClient("people")

	gotETag, got := sdkEntity(t, after)
	if gotETag != wantETag || !reflect.DeepEqual(got, want) {
		t.Errorf("after restore ETag %s, entity %v; want %s, %v", gotETag, got, wantETag, want)
	}

	if _, err := after.UpdateEntity(t.Context(), entity, &aztables.UpdateEntityOptions{
		IfMatch: &wantETag, UpdateMode: aztables.UpdateModeReplace,
	}); err != nil {
		t.Errorf("UpdateEntity with the ETag from before the restore: %v", err)
	}

	if newETag, _ := sdkEntity(t, after); newETag == wantETag {
		t.Errorf("ETag did not change on the update")
	}
}
