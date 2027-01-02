package tablestorage_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func newNullAnnotClient(t *testing.T, tableName string) *aztables.Client {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{TableStorage: cloudP.TableStorage})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := aztables.NewServiceClientWithNoCredential(ts.URL+"/", &aztables.ClientOptions{
		ClientOptions: policy.ClientOptions{
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	})
	if err != nil {
		t.Fatalf("NewServiceClientWithNoCredential: %v", err)
	}

	if _, err := svc.CreateTable(context.Background(), tableName, nil); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	return svc.NewClient(tableName)
}

func TestSDKDropsNullPropertiesAndStaleTypeAnnotation(t *testing.T) {
	ctx := context.Background()
	client := newNullAnnotClient(t, "nullannot")

	// Null property and its companion @odata.type annotation must be omitted on read.
	insertBody, err := json.Marshal(map[string]any{
		"PartitionKey":      "p",
		"RowKey":            "nullrow",
		"Keep":              "yes",
		"Drop":              nil,
		"Drop@odata.type":   "Edm.String",
		"Amount":            "42",
		"Amount@odata.type": "Edm.Int64",
	})
	if err != nil {
		t.Fatalf("marshal insert: %v", err)
	}

	if _, err := client.AddEntity(ctx, insertBody, nil); err != nil {
		t.Fatalf("AddEntity: %v", err)
	}

	got, err := client.GetEntity(ctx, "p", "nullrow", nil)
	if err != nil {
		t.Fatalf("GetEntity after insert: %v", err)
	}

	var props map[string]any
	if err := json.Unmarshal(got.Value, &props); err != nil {
		t.Fatalf("unmarshal after insert: %v", err)
	}

	if props["Keep"] != "yes" {
		t.Errorf("Keep = %#v, want \"yes\"", props["Keep"])
	}

	if _, exists := props["Drop"]; exists {
		t.Errorf("Drop should be omitted, got %#v", props["Drop"])
	}

	if _, exists := props["Drop@odata.type"]; exists {
		t.Errorf("Drop@odata.type should be omitted, got %#v", props["Drop@odata.type"])
	}

	if props["Amount@odata.type"] != "Edm.Int64" || props["Amount"] != "42" {
		t.Errorf("initial Amount = %#v (type=%#v), want \"42\" (Edm.Int64)", props["Amount"], props["Amount@odata.type"])
	}

	// Merge an annotated Edm.Int64 into a plain string; stale annotation must be removed.
	mergeBody, err := json.Marshal(map[string]any{
		"PartitionKey": "p",
		"RowKey":       "nullrow",
		"Amount":       "forty-two",
	})
	if err != nil {
		t.Fatalf("marshal merge: %v", err)
	}

	ifMatch := azcore.ETagAny
	if _, err := client.UpdateEntity(ctx, mergeBody, &aztables.UpdateEntityOptions{
		IfMatch:    &ifMatch,
		UpdateMode: aztables.UpdateModeMerge,
	}); err != nil {
		t.Fatalf("UpdateEntity merge: %v", err)
	}

	gotAfter, err := client.GetEntity(ctx, "p", "nullrow", nil)
	if err != nil {
		t.Fatalf("GetEntity after merge: %v", err)
	}

	var after map[string]any
	if err := json.Unmarshal(gotAfter.Value, &after); err != nil {
		t.Fatalf("unmarshal after merge: %v", err)
	}

	s, ok := after["Amount"].(string)
	if !ok || s != "forty-two" {
		t.Errorf("Amount after merge = %#v (%T), want string \"forty-two\"", after["Amount"], after["Amount"])
	}

	if _, exists := after["Amount@odata.type"]; exists {
		t.Errorf("stale Amount@odata.type should be removed after merge, got %#v", after["Amount@odata.type"])
	}
}
