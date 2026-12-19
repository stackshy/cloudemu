package tablestorage_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// Create Table rejects names outside the Azure naming rules with 400
// InvalidResourceName instead of creating the table.
func TestSDKCreateTableInvalidName(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{TableStorage: cloudP.TableStorage}))
	t.Cleanup(ts.Close)

	svc, err := aztables.NewServiceClientWithNoCredential(ts.URL+"/", &aztables.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatalf("NewServiceClientWithNoCredential: %v", err)
	}

	ctx := context.Background()

	for _, name := range []string{"1bad", "ab", "has-dash", "has_underscore"} {
		_, err := svc.CreateTable(ctx, name, nil)

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.ErrorCode != "InvalidResourceName" {
			t.Errorf("create table %q: want InvalidResourceName, got %v", name, err)
		}
	}

	if _, err := svc.CreateTable(ctx, "GoodTable1", nil); err != nil {
		t.Errorf("create valid table: %v", err)
	}
}
