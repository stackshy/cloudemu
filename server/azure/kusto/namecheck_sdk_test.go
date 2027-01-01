package kusto_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/kusto/armkusto"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func TestSDKKustoNameChecks(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	clusters, err := armkusto.NewClustersClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewClustersClient: %v", err)
	}

	databases, err := armkusto.NewDatabasesClient(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatalf("NewDatabasesClient: %v", err)
	}

	check := func(name string) *armkusto.CheckNameResult {
		got, checkErr := clusters.CheckNameAvailability(ctx, "eastus", armkusto.ClusterCheckNameRequest{
			Name: to.Ptr(name), Type: to.Ptr("Microsoft.Kusto/clusters"),
		}, nil)
		if checkErr != nil {
			t.Fatalf("check %s: %v", name, checkErr)
		}

		return &got.CheckNameResult
	}

	if got := check("adx-bad"); *got.NameAvailable || string(*got.Reason) != "Invalid" {
		t.Fatalf("invalid name: %+v", got)
	}

	if got := check("sdkcheck"); !*got.NameAvailable {
		t.Fatalf("free name: %+v", got)
	}

	createCluster(t, ctx, clusters)

	_, err = databases.CheckNameAvailability(ctx, rgName, "nocluster", armkusto.CheckNameRequest{
		Name: to.Ptr("db"), Type: to.Ptr(armkusto.TypeMicrosoftKustoClustersDatabases),
	}, nil)
	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound || re.ErrorCode != "ResourceNotFound" {
		t.Fatalf("database name check of a missing cluster: got %v, want 404 ResourceNotFound", err)
	}
}
