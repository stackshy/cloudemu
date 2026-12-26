package azure_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armlocks"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestResourceManagerObservesChaos: a chaos rule on the locks, predefined tags,
// provider registrations, deployments and resource groups reaches an ARM SDK
// client that writes and reads them. While every one of those operations
// fails, a write of an unrelated resource still passes the lock, registration
// and group gates.
func TestResourceManagerObservesChaos(t *testing.T) {
	const (
		sub   = "00000000-0000-0000-0000-000000000001"
		group = "rg-chaos"
		vnet  = "/subscriptions/" + sub + "/resourceGroups/" + group + "/providers/Microsoft.Network/virtualNetworks/vn"
	)

	engine := chaos.New(config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
	t.Cleanup(engine.Stop)

	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(
		config.WithAccountID(sub), config.WithInterceptors(engine))))
	t.Cleanup(ts.Close)

	opts := sdkconfig.AzureClientOptions(ts.URL, ts.Client())

	arm, err := armresources.NewClientFactory(sub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	locks, err := armlocks.NewManagementLocksClient(sub, sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	groups, tags, providers, deployments := arm.NewResourceGroupsClient(), arm.NewTagsClient(),
		arm.NewProvidersClient(), arm.NewDeploymentsClient()

	ops := []struct {
		service, operation string
		call               func(ctx context.Context) error
	}{
		{"resourcegroups", "CreateOrUpdateResourceGroup", func(ctx context.Context) error {
			_, err := groups.CreateOrUpdate(ctx, group, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
			return err
		}},
		{"resourcegroups", "GetResourceGroup", func(ctx context.Context) error {
			_, err := groups.Get(ctx, group, nil)
			return err
		}},
		{"predefinedtags", "CreateOrUpdateTagName", func(ctx context.Context) error {
			_, err := tags.CreateOrUpdate(ctx, "team", nil)
			return err
		}},
		{"predefinedtags", "ListTagNames", func(ctx context.Context) error {
			_, err := tags.NewListPager(nil).NextPage(ctx)
			return err
		}},
		{"rpregistration", "RegisterProvider", func(ctx context.Context) error {
			_, err := providers.Register(ctx, "Microsoft.Cache", nil)
			return err
		}},
		{"rpregistration", "GetRegistration", func(ctx context.Context) error {
			_, err := providers.Get(ctx, "Microsoft.Cache", nil)
			return err
		}},
		{"armdeployments", "CreateOrUpdateDeployment", func(ctx context.Context) error {
			_, err := deployments.BeginCreateOrUpdate(ctx, group, "dep", armresources.Deployment{
				Properties: &armresources.DeploymentProperties{
					Mode: to.Ptr(armresources.DeploymentModeIncremental),
					Template: map[string]any{
						"$schema":        "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
						"contentVersion": "1.0.0.0", "resources": []any{},
					},
				},
			}, nil)

			return err
		}},
		{"armdeployments", "GetDeployment", func(ctx context.Context) error {
			_, err := deployments.Get(ctx, group, "dep", nil)
			return err
		}},
		{"managementlocks", "CreateOrUpdateLock", func(ctx context.Context) error {
			_, err := locks.CreateOrUpdateAtResourceGroupLevel(ctx, group, "keep", armlocks.ManagementLockObject{
				Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(armlocks.LockLevelCanNotDelete)},
			}, nil)

			return err
		}},
		{"managementlocks", "GetLock", func(ctx context.Context) error {
			_, err := locks.GetAtResourceGroupLevel(ctx, group, "keep", nil)
			return err
		}},
	}

	for _, op := range ops {
		rule := engine.Apply(chaos.ProbabilisticFailure(op.service, op.operation, errors.New("boom"), 1, time.Hour))
		if err := op.call(t.Context()); err == nil {
			t.Errorf("%s.%s succeeded under a certain fault", op.service, op.operation)
		}

		rule.Stop()

		if err := op.call(t.Context()); err != nil {
			t.Errorf("%s.%s without a fault: %v", op.service, op.operation, err)
		}
	}

	for _, op := range ops {
		rule := engine.Apply(chaos.ServiceOutage(op.service, time.Hour))
		t.Cleanup(rule.Stop)
	}

	if _, err := arm.NewClient().BeginCreateOrUpdateByID(t.Context(), vnet, "2023-09-01", armresources.GenericResource{
		Location: to.Ptr("eastus"),
		Properties: map[string]any{
			"addressSpace": map[string]any{"addressPrefixes": []string{"10.0.0.0/16"}},
		},
	}, nil); err != nil {
		t.Errorf("a virtual network write failed while only the resource manager services are out: %v", err)
	}
}
