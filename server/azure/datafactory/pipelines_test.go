package datafactory_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/datafactory/armdatafactory/v9"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// pipelineError returns the HTTP status and ARM error code of err.
func pipelineError(err error) (status int, code string) {
	var respErr *azcore.ResponseError
	if errors.As(err, &respErr) {
		return respErr.StatusCode, respErr.ErrorCode
	}

	return 0, ""
}

func TestSDKPipelines(t *testing.T) {
	ctx := context.Background()
	ts := newServer(t)
	do(t, ts, http.MethodPut, factoryURL(ts, "rg1", "adf1"), map[string]any{"location": "eastus"})

	client, err := armdatafactory.NewPipelinesClient(subID, sdkconfig.AzureCredential(), &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
			}},
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	})
	if err != nil {
		t.Fatalf("NewPipelinesClient: %v", err)
	}

	wait := armdatafactory.PipelineResource{Properties: &armdatafactory.Pipeline{
		Activities: []armdatafactory.ActivityClassification{&armdatafactory.WaitActivity{
			Name:           to.Ptr("pause"),
			Type:           to.Ptr("Wait"),
			TypeProperties: &armdatafactory.WaitActivityTypeProperties{WaitTimeInSeconds: 5},
		}},
	}}

	created, err := client.CreateOrUpdate(ctx, "rg1", "adf1", "pl1", wait, nil)
	if err != nil {
		t.Fatalf("CreateOrUpdate: %v", err)
	}

	got, err := client.Get(ctx, "rg1", "adf1", "pl1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Etag == nil || *got.Etag != *created.Etag || len(got.Properties.Activities) != 1 {
		t.Fatalf("Get = %+v", got.PipelineResource)
	}

	// An empty pipeline must still come back with its properties.
	empty, err := client.CreateOrUpdate(ctx, "rg1", "adf1", "empty",
		armdatafactory.PipelineResource{Properties: &armdatafactory.Pipeline{}}, nil)
	if err != nil || empty.Properties == nil {
		t.Fatalf("empty pipeline = %+v, %v", empty.PipelineResource, err)
	}

	stale := &armdatafactory.PipelinesClientCreateOrUpdateOptions{IfMatch: to.Ptr(`"stale"`)}
	_, err = client.CreateOrUpdate(ctx, "rg1", "adf1", "pl1", wait, stale)
	if status, code := pipelineError(err); status != http.StatusPreconditionFailed || code != "PreconditionFailed" {
		t.Fatalf("stale If-Match: %v", err)
	}

	var names []string

	pager := client.NewListByFactoryPager("rg1", "adf1", nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatalf("ListByFactory: %v", err)
		}

		for _, p := range page.Value {
			names = append(names, *p.Name)
		}
	}

	if len(names) != 2 || names[0] != "empty" || names[1] != "pl1" {
		t.Fatalf("names = %v", names)
	}

	if _, err := client.Delete(ctx, "rg1", "adf1", "pl1", nil); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err = client.Get(ctx, "rg1", "adf1", "pl1", nil)
	if status, code := pipelineError(err); status != http.StatusNotFound || code != "ResourceNotFound" {
		t.Fatalf("Get after delete: %v", err)
	}
}
