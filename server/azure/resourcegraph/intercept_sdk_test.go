package resourcegraph_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestInterceptorsSeeResourceGraphQuery: a query is one inventory call, and an
// injected fault reaches the client as an ARM error.
func TestInterceptorsSeeResourceGraphQuery(t *testing.T) {
	spy := &drivertest.Spy{}
	ts := httptest.NewTLSServer(azureserver.New(azureserver.DriversFrom(cloudemu.NewAzure(config.WithInterceptors(spy)))))
	t.Cleanup(ts.Close)

	c, err := armresourcegraph.NewClient(sdkconfig.AzureCredential(), sdkconfig.AzureClientOptions(ts.URL, ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	query := armresourcegraph.QueryRequest{Query: to.Ptr("Resources | project id")}
	if _, err := c.Resources(t.Context(), query, nil); err != nil {
		t.Fatal(err)
	}

	if calls := spy.Take(); len(calls) != 1 || calls[0] != "ListAll" {
		t.Errorf("the interceptors saw %v, want one ListAll", calls)
	}

	spy.Fail("ListAll", cerrors.New(cerrors.PermissionDenied, "injected"))

	var azErr *azcore.ResponseError
	if _, err := c.Resources(t.Context(), query, nil); !errors.As(err, &azErr) || azErr.StatusCode != http.StatusForbidden {
		t.Errorf("query with an injected fault = %v, want 403", err)
	}
}
