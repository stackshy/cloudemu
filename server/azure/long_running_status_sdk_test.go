package azure_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/chaos/armchaos"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/devcenter/armdevcenter"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/loadtesting/armloadtesting"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	lroSub = "11111111-1111-1111-1111-111111111111"
	lroRG  = "rg-lro"
)

// statusLog keeps the status of every DELETE reply the SDK receives.
type statusLog struct{ deletes []int }

func (l *statusLog) Do(req *policy.Request) (*http.Response, error) {
	resp, err := req.Next()
	if err == nil && req.Raw().Method == http.MethodDelete {
		l.deletes = append(l.deletes, resp.StatusCode)
	}

	return resp, err
}

func lroOptions(t *testing.T) (*arm.ClientOptions, *statusLog) {
	t.Helper()

	cloudP := cloudemu.NewAzure(config.WithAzureSubscriptions(lroSub))
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudP))
	t.Cleanup(ts.Close)

	log := &statusLog{}
	opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{
			ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
			Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
				cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
			},
		},
		Transport:       ts.Client(),
		PerCallPolicies: []policy.Policy{log},
	}}

	groups, err := armresources.NewResourceGroupsClient(lroSub, sdkconfig.AzureCredential(), opts)
	noErr(t, err)

	_, err = groups.CreateOrUpdate(context.Background(), lroRG, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	noErr(t, err)

	return opts, log
}

func noErr(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// finish polls a long-running operation to its end.
func finish[T any](t *testing.T, poller *runtime.Poller[T], err error) T {
	t.Helper()
	noErr(t, err)

	out, err := poller.PollUntilDone(context.Background(), nil)
	noErr(t, err)

	return out
}

func wantNotFound(t *testing.T, err error) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
		t.Fatalf("err = %v, want 404", err)
	}
}

func wantDeletes(t *testing.T, log *statusLog, want ...int) {
	t.Helper()

	if !slices.Equal(log.deletes, want) {
		t.Fatalf("delete statuses = %v, want %v", log.deletes, want)
	}
}

func TestDevCenterDeleteIsLongRunning(t *testing.T) {
	ctx := context.Background()
	opts, log := lroOptions(t)
	client, err := armdevcenter.NewDevCentersClient(lroSub, sdkconfig.AzureCredential(), opts)
	noErr(t, err)

	poller, err := client.BeginCreateOrUpdate(ctx, lroRG, "dc-one", armdevcenter.DevCenter{Location: to.Ptr("eastus")}, nil)
	finish(t, poller, err)

	for range 2 {
		del, err := client.BeginDelete(ctx, lroRG, "dc-one", nil)
		finish(t, del, err)
	}

	_, err = client.Get(ctx, lroRG, "dc-one", nil)
	wantNotFound(t, err)
	wantDeletes(t, log, http.StatusAccepted, http.StatusNoContent)
}

func TestLoadTestDeleteIsLongRunning(t *testing.T) {
	ctx := context.Background()
	opts, log := lroOptions(t)
	client, err := armloadtesting.NewLoadTestsClient(lroSub, sdkconfig.AzureCredential(), opts)
	noErr(t, err)

	poller, err := client.BeginCreateOrUpdate(ctx, lroRG, "lt-one",
		armloadtesting.LoadTestResource{Location: to.Ptr("eastus")}, nil)
	finish(t, poller, err)

	for range 2 {
		del, err := client.BeginDelete(ctx, lroRG, "lt-one", nil)
		finish(t, del, err)
	}

	_, err = client.Get(ctx, lroRG, "lt-one", nil)
	wantNotFound(t, err)
	wantDeletes(t, log, http.StatusAccepted, http.StatusNoContent)
}

func TestChaosExperimentDeleteIsLongRunning(t *testing.T) {
	ctx := context.Background()
	opts, log := lroOptions(t)
	client, err := armchaos.NewExperimentsClient(lroSub, sdkconfig.AzureCredential(), opts)
	noErr(t, err)

	poller, err := client.BeginCreateOrUpdate(ctx, lroRG, "ex-one", armchaos.Experiment{
		Location:   to.Ptr("eastus"),
		Properties: &armchaos.ExperimentProperties{Selectors: []armchaos.TargetSelectorClassification{}, Steps: []*armchaos.ExperimentStep{}},
	}, nil)
	finish(t, poller, err)

	upd, err := client.BeginUpdate(ctx, lroRG, "ex-one",
		armchaos.ExperimentUpdate{Tags: map[string]*string{"env": to.Ptr("dev")}}, nil)
	if got := finish(t, upd, err); got.Tags["env"] == nil || *got.Tags["env"] != "dev" {
		t.Fatalf("tags after update = %v", got.Tags)
	}

	del, err := client.BeginDelete(ctx, lroRG, "ex-one", nil)
	finish(t, del, err)

	_, err = client.Get(ctx, lroRG, "ex-one", nil)
	wantNotFound(t, err)
	wantDeletes(t, log, http.StatusAccepted)
}
