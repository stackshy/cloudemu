package loganalytics_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/operationalinsights/armoperationalinsights"
)

func TestSDKLogAnalyticsWorkspaceUpdate(t *testing.T) {
	ctx := context.Background()
	client, _ := newWorkspacesClient(t)

	_, err := client.Update(ctx, testRG, "ghost-ws", armoperationalinsights.WorkspacePatch{}, nil)

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
		t.Fatalf("update of a missing workspace: got %v, want 404", err)
	}

	poller, err := client.BeginCreateOrUpdate(ctx, testRG, "upd-ws", armoperationalinsights.Workspace{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"env": to.Ptr("test")},
		Properties: &armoperationalinsights.WorkspaceProperties{
			RetentionInDays: to.Ptr(int32(45)),
		},
	}, nil)
	if err == nil {
		_, err = poller.PollUntilDone(ctx, nil)
	}

	if err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := client.Update(ctx, testRG, "upd-ws", armoperationalinsights.WorkspacePatch{
		Properties: &armoperationalinsights.WorkspaceProperties{RetentionInDays: to.Ptr(int32(120))},
	}, nil)
	if err != nil {
		t.Fatalf("update retention: %v", err)
	}

	if *got.Properties.RetentionInDays != 120 || *got.Tags["env"] != "test" {
		t.Fatalf("update retention: got %d, %v", *got.Properties.RetentionInDays, got.Tags)
	}

	_, err = client.Update(ctx, testRG, "upd-ws", armoperationalinsights.WorkspacePatch{
		Tags: map[string]*string{"team": to.Ptr("core")},
		Properties: &armoperationalinsights.WorkspaceProperties{
			SKU: &armoperationalinsights.WorkspaceSKU{Name: to.Ptr(armoperationalinsights.WorkspaceSKUNameEnumStandalone)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("update sku and tags: %v", err)
	}

	read, err := client.Get(ctx, testRG, "upd-ws", nil)
	if err != nil {
		t.Fatalf("get: %v", err)
	}

	if *read.Properties.RetentionInDays != 120 || *read.Properties.SKU.Name != armoperationalinsights.WorkspaceSKUNameEnumStandalone ||
		len(read.Tags) != 1 || *read.Tags["team"] != "core" || *read.Location != "eastus" {
		t.Fatalf("read after update: %+v %+v", read.Workspace, read.Properties)
	}
}
