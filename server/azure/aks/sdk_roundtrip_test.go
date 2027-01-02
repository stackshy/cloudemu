package aks_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice/v6"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// ensureRG creates a resource group so tests can PUT resources into it. Real
// Azure requires the group to exist first (the emulator enforces this via a
// pre-dispatch gate), so tests must provision it before their resource ops.
func ensureRG(t *testing.T, ts *httptest.Server, sub, rg string) {
	t.Helper()

	url := ts.URL + "/subscriptions/" + sub + "/resourcegroups/" + rg + "?api-version=2021-04-01"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPut, url,
		strings.NewReader(`{"location":"eastus"}`))
	if err != nil {
		t.Fatalf("ensureRG new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("ensureRG PUT %s: %v", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("ensureRG %s: unexpected status %d", url, resp.StatusCode)
	}
}

func newSDKClients(t *testing.T) (
	*armcontainerservice.ManagedClustersClient,
	*armcontainerservice.AgentPoolsClient,
	*armcontainerservice.MaintenanceConfigurationsClient,
) {
	_, clusters, pools, maintenance := newSDKTestEnvironment(t)

	return clusters, pools, maintenance
}

func newSDKTestEnvironment(t *testing.T) (
	*httptest.Server,
	*armcontainerservice.ManagedClustersClient,
	*armcontainerservice.AgentPoolsClient,
	*armcontainerservice.MaintenanceConfigurationsClient,
) {
	t.Helper()

	cloudP := cloudemu.NewAzure()
	srv := azureserver.New(azureserver.Drivers{AKS: cloudP.AKS})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	myCloud := cloud.Configuration{
		ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
		Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {
				Endpoint: ts.URL,
				Audience: "https://management.azure.com",
			},
		},
	}

	opts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud:     myCloud,
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}

	cf, err := armcontainerservice.NewClientFactory("sub-1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	return ts, cf.NewManagedClustersClient(), cf.NewAgentPoolsClient(), cf.NewMaintenanceConfigurationsClient()
}

func TestSDKAKSManagedClusterLifecycle(t *testing.T) {
	clusters, _, _ := newSDKClients(t)
	ctx := context.Background()

	poller, err := clusters.BeginCreateOrUpdate(ctx, "rg-1", "k8s-1", armcontainerservice.ManagedCluster{
		Location: to.Ptr("eastus"),
		Properties: &armcontainerservice.ManagedClusterProperties{
			KubernetesVersion: to.Ptr("1.29.5"),
			DNSPrefix:         to.Ptr("k8s-1-dns"),
			AgentPoolProfiles: []*armcontainerservice.ManagedClusterAgentPoolProfile{
				{
					Name:   to.Ptr("system"),
					Count:  to.Ptr[int32](2),
					VMSize: to.Ptr("Standard_DS2_v2"),
					Mode:   to.Ptr(armcontainerservice.AgentPoolModeSystem),
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}

	resp, err := poller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}

	if resp.ManagedCluster.Name == nil || *resp.ManagedCluster.Name != "k8s-1" {
		t.Fatalf("got name %v, want k8s-1", resp.ManagedCluster.Name)
	}

	if resp.ManagedCluster.Properties == nil || resp.ManagedCluster.Properties.Fqdn == nil ||
		*resp.ManagedCluster.Properties.Fqdn == "" {
		t.Fatal("expected Fqdn populated on response")
	}

	got, err := clusters.Get(ctx, "rg-1", "k8s-1", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if *got.ManagedCluster.Properties.KubernetesVersion != "1.29.5" {
		t.Fatalf("got k8s version %q, want 1.29.5", *got.ManagedCluster.Properties.KubernetesVersion)
	}

	// PATCH (update tags).
	patchPoller, err := clusters.BeginUpdateTags(ctx, "rg-1", "k8s-1", armcontainerservice.TagsObject{
		Tags: map[string]*string{"env": to.Ptr("prod")},
	}, nil)
	if err != nil {
		t.Fatalf("BeginUpdateTags: %v", err)
	}

	patchResp, err := patchPoller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("UpdateTags PollUntilDone: %v", err)
	}

	if val := patchResp.ManagedCluster.Tags["env"]; val == nil || *val != "prod" {
		t.Fatalf("expected env=prod tag after PATCH")
	}

	// List under resource group.
	pager := clusters.NewListByResourceGroupPager("rg-1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(page.Value) != 1 {
		t.Fatalf("got %d clusters, want 1", len(page.Value))
	}

	// Subscription-wide list.
	subPager := clusters.NewListPager(nil)

	subPage, err := subPager.NextPage(ctx)
	if err != nil {
		t.Fatalf("subscription List: %v", err)
	}

	if len(subPage.Value) != 1 {
		t.Fatalf("got %d clusters across subscription, want 1", len(subPage.Value))
	}

	// Rotate certs.
	rotPoller, err := clusters.BeginRotateClusterCertificates(ctx, "rg-1", "k8s-1", nil)
	if err != nil {
		t.Fatalf("BeginRotateClusterCertificates: %v", err)
	}

	if _, err := rotPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Rotate PollUntilDone: %v", err)
	}

	// Delete.
	delPoller, err := clusters.BeginDelete(ctx, "rg-1", "k8s-1", nil)
	if err != nil {
		t.Fatalf("BeginDelete: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Delete PollUntilDone: %v", err)
	}

	if _, err := clusters.Get(ctx, "rg-1", "k8s-1", nil); err == nil {
		t.Fatal("expected NotFound after delete")
	}
}

func TestSDKAKSAgentPoolLifecycle(t *testing.T) {
	clusters, pools, _ := newSDKClients(t)
	ctx := context.Background()

	// Create cluster first.
	cPoller, err := clusters.BeginCreateOrUpdate(ctx, "rg-1", "k8s-1", armcontainerservice.ManagedCluster{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("Cluster BeginCreateOrUpdate: %v", err)
	}

	if _, err := cPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Cluster PollUntilDone: %v", err)
	}

	// Create pool.
	poolPoller, err := pools.BeginCreateOrUpdate(ctx, "rg-1", "k8s-1", "userpool", armcontainerservice.AgentPool{
		Properties: &armcontainerservice.ManagedClusterAgentPoolProfileProperties{
			Count:  to.Ptr[int32](4),
			VMSize: to.Ptr("Standard_D4s_v3"),
			Mode:   to.Ptr(armcontainerservice.AgentPoolModeUser),
		},
	}, nil)
	if err != nil {
		t.Fatalf("Pool BeginCreateOrUpdate: %v", err)
	}

	poolResp, err := poolPoller.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatalf("Pool PollUntilDone: %v", err)
	}

	if poolResp.AgentPool.Name == nil || *poolResp.AgentPool.Name != "userpool" {
		t.Fatalf("got pool name %v, want userpool", poolResp.AgentPool.Name)
	}

	if *poolResp.AgentPool.Properties.Count != 4 {
		t.Fatalf("got count %d, want 4", *poolResp.AgentPool.Properties.Count)
	}

	// Get.
	got, err := pools.Get(ctx, "rg-1", "k8s-1", "userpool", nil)
	if err != nil {
		t.Fatalf("Pool Get: %v", err)
	}

	if *got.AgentPool.Properties.VMSize != "Standard_D4s_v3" {
		t.Fatalf("got vmSize %q, want Standard_D4s_v3", *got.AgentPool.Properties.VMSize)
	}

	// List.
	pager := pools.NewListPager("rg-1", "k8s-1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("Pool List: %v", err)
	}

	if len(page.Value) != 1 {
		t.Fatalf("got %d pools, want 1", len(page.Value))
	}

	// Delete.
	delPoller, err := pools.BeginDelete(ctx, "rg-1", "k8s-1", "userpool", nil)
	if err != nil {
		t.Fatalf("Pool BeginDelete: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Pool delete poll: %v", err)
	}

	if _, err := pools.Get(ctx, "rg-1", "k8s-1", "userpool", nil); err == nil {
		t.Fatal("expected NotFound after pool delete")
	}
}

func TestSDKAKSMaintenanceConfigLifecycle(t *testing.T) {
	clusters, _, mc := newSDKClients(t)
	ctx := context.Background()

	cPoller, err := clusters.BeginCreateOrUpdate(ctx, "rg-1", "k8s-1", armcontainerservice.ManagedCluster{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("Cluster BeginCreateOrUpdate: %v", err)
	}

	if _, err := cPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Cluster PollUntilDone: %v", err)
	}

	created, err := mc.CreateOrUpdate(ctx, "rg-1", "k8s-1", "default", armcontainerservice.MaintenanceConfiguration{
		Properties: &armcontainerservice.MaintenanceConfigurationProperties{
			TimeInWeek: []*armcontainerservice.TimeInWeek{},
		},
	}, nil)
	if err != nil {
		t.Fatalf("MaintenanceConfig CreateOrUpdate: %v", err)
	}

	if *created.MaintenanceConfiguration.Name != "default" {
		t.Fatalf("got name %q, want default", *created.MaintenanceConfiguration.Name)
	}

	_, err = mc.CreateOrUpdate(ctx, "rg-1", "k8s-1", "invalid", armcontainerservice.MaintenanceConfiguration{
		Properties: &armcontainerservice.MaintenanceConfigurationProperties{
			TimeInWeek: []*armcontainerservice.TimeInWeek{{
				Day: to.Ptr(armcontainerservice.WeekDay("Funday")),
			}},
		},
	}, nil)

	var responseErr *azcore.ResponseError
	if !errors.As(err, &responseErr) ||
		responseErr.StatusCode != http.StatusBadRequest ||
		responseErr.ErrorCode != "InvalidParameter" {
		t.Fatalf("MaintenanceConfig invalid day: err = %v, want HTTP 400 InvalidParameter", err)
	}

	invalidWindows := []struct {
		name   string
		window *armcontainerservice.MaintenanceWindow
	}{
		{
			name: "invalid-weekly",
			window: &armcontainerservice.MaintenanceWindow{
				DurationHours: to.Ptr[int32](4),
				StartTime:     to.Ptr("02:00"),
				Schedule: &armcontainerservice.Schedule{
					Weekly: &armcontainerservice.WeeklySchedule{
						DayOfWeek:     to.Ptr(armcontainerservice.WeekDay("Funday")),
						IntervalWeeks: to.Ptr[int32](1),
					},
				},
			},
		},
		{
			name: "invalid-relative-monthly",
			window: &armcontainerservice.MaintenanceWindow{
				DurationHours: to.Ptr[int32](4),
				StartTime:     to.Ptr("02:00"),
				Schedule: &armcontainerservice.Schedule{
					RelativeMonthly: &armcontainerservice.RelativeMonthlySchedule{
						DayOfWeek:      to.Ptr(armcontainerservice.WeekDay("Funday")),
						IntervalMonths: to.Ptr[int32](1),
						WeekIndex:      to.Ptr(armcontainerservice.TypeFirst),
					},
				},
			},
		},
	}

	for _, tt := range invalidWindows {
		_, err = mc.CreateOrUpdate(ctx, "rg-1", "k8s-1", tt.name, armcontainerservice.MaintenanceConfiguration{
			Properties: &armcontainerservice.MaintenanceConfigurationProperties{
				MaintenanceWindow: tt.window,
			},
		}, nil)

		if !errors.As(err, &responseErr) ||
			responseErr.StatusCode != http.StatusBadRequest ||
			responseErr.ErrorCode != "InvalidParameter" {
			t.Fatalf(
				"MaintenanceConfig %s: err = %v, want HTTP 400 InvalidParameter",
				tt.name,
				err,
			)
		}
	}

	if _, err := mc.Get(ctx, "rg-1", "k8s-1", "default", nil); err != nil {
		t.Fatalf("MaintenanceConfig Get: %v", err)
	}

	pager := mc.NewListByManagedClusterPager("rg-1", "k8s-1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil {
		t.Fatalf("MaintenanceConfig List: %v", err)
	}

	if len(page.Value) != 1 {
		t.Fatalf("got %d maintenance configs, want 1", len(page.Value))
	}

	if _, err := mc.Delete(ctx, "rg-1", "k8s-1", "default", nil); err != nil {
		t.Fatalf("MaintenanceConfig Delete: %v", err)
	}

	if _, err := mc.Get(ctx, "rg-1", "k8s-1", "default", nil); err == nil {
		t.Fatal("expected NotFound after maintenance config delete")
	}

	if _, err := mc.Delete(ctx, "rg-1", "k8s-1", "missing", nil); err != nil {
		t.Fatalf("MaintenanceConfig Delete missing: %v", err)
	}
}

func TestSDKAKSMaintenanceConfigDeleteStatus(t *testing.T) {
	ts, clusters, _, mc := newSDKTestEnvironment(t)
	ctx := context.Background()

	poller, err := clusters.BeginCreateOrUpdate(ctx, "rg-1", "k8s-1", armcontainerservice.ManagedCluster{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("Cluster BeginCreateOrUpdate: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Cluster PollUntilDone: %v", err)
	}

	if _, err := mc.CreateOrUpdate(ctx, "rg-1", "k8s-1", "default", armcontainerservice.MaintenanceConfiguration{
		Properties: &armcontainerservice.MaintenanceConfigurationProperties{},
	}, nil); err != nil {
		t.Fatalf("MaintenanceConfig CreateOrUpdate: %v", err)
	}

	url := ts.URL + "/subscriptions/sub-1/resourceGroups/rg-1/providers/" +
		"Microsoft.ContainerService/managedClusters/k8s-1/maintenanceConfigurations/default?api-version=2025-02-01"

	deleteConfig := func() int {
		t.Helper()

		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
		if err != nil {
			t.Fatalf("MaintenanceConfig DELETE request: %v", err)
		}

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("MaintenanceConfig DELETE: %v", err)
		}
		defer resp.Body.Close()

		return resp.StatusCode
	}

	if got := deleteConfig(); got != http.StatusOK {
		t.Fatalf("existing maintenance config DELETE status = %d, want %d", got, http.StatusOK)
	}
	if got := deleteConfig(); got != http.StatusNoContent {
		t.Fatalf("missing maintenance config DELETE status = %d, want %d", got, http.StatusNoContent)
	}
}

// TestSDKAKSDeleteMissingIsIdempotent asserts ARM DELETE is idempotent: deleting
// a never-created managed cluster or agent pool completes without error (204),
// matching the AKS swagger (DELETE documents 202/204).
func TestSDKAKSDeleteMissingIsIdempotent(t *testing.T) {
	clusters, pools, _ := newSDKClients(t)
	ctx := context.Background()

	delPoller, err := clusters.BeginDelete(ctx, "rg-1", "ghost", nil)
	if err != nil {
		t.Fatalf("cluster BeginDelete: %v", err)
	}

	if _, err := delPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("cluster delete of missing resource: %v", err)
	}

	// Create a cluster so the agent-pool path resolves, then delete a missing pool.
	cPoller, err := clusters.BeginCreateOrUpdate(ctx, "rg-1", "k8s-1", armcontainerservice.ManagedCluster{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("Cluster BeginCreateOrUpdate: %v", err)
	}

	if _, err := cPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Cluster PollUntilDone: %v", err)
	}

	poolPoller, err := pools.BeginDelete(ctx, "rg-1", "k8s-1", "ghost", nil)
	if err != nil {
		t.Fatalf("pool BeginDelete: %v", err)
	}

	if _, err := poolPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("pool delete of missing resource: %v", err)
	}
}

func TestSDKAKSListClusterAdminCredential(t *testing.T) {
	clusters, _, _ := newSDKClients(t)
	ctx := context.Background()

	cPoller, err := clusters.BeginCreateOrUpdate(ctx, "rg-1", "k8s-1", armcontainerservice.ManagedCluster{
		Location: to.Ptr("eastus"),
	}, nil)
	if err != nil {
		t.Fatalf("Cluster BeginCreateOrUpdate: %v", err)
	}

	if _, err := cPoller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("Cluster PollUntilDone: %v", err)
	}

	resp, err := clusters.ListClusterAdminCredentials(ctx, "rg-1", "k8s-1", nil)
	if err != nil {
		t.Fatalf("ListClusterAdminCredentials: %v", err)
	}

	if len(resp.CredentialResults.Kubeconfigs) != 1 {
		t.Fatalf("got %d kubeconfigs, want 1", len(resp.CredentialResults.Kubeconfigs))
	}

	value := resp.CredentialResults.Kubeconfigs[0].Value
	if !strings.Contains(string(value), "AKS-DATAPLANE-NOT-IMPLEMENTED") {
		t.Fatalf("expected stub kubeconfig to mention not-implemented sentinel; got: %s", string(value))
	}

	userResp, err := clusters.ListClusterUserCredentials(ctx, "rg-1", "k8s-1", nil)
	if err != nil {
		t.Fatalf("ListClusterUserCredentials: %v", err)
	}

	if len(userResp.CredentialResults.Kubeconfigs) != 1 {
		t.Fatalf("user kubeconfigs: got %d, want 1", len(userResp.CredentialResults.Kubeconfigs))
	}

	monResp, err := clusters.ListClusterMonitoringUserCredentials(ctx, "rg-1", "k8s-1", nil)
	if err != nil {
		t.Fatalf("ListClusterMonitoringUserCredentials: %v", err)
	}

	if len(monResp.CredentialResults.Kubeconfigs) != 1 {
		t.Fatalf("monitoring kubeconfigs: got %d, want 1", len(monResp.CredentialResults.Kubeconfigs))
	}
}

func TestSDKAKSUpdateTagsOmittedKeepsTags(t *testing.T) {
	clusters, _, _ := newSDKClients(t)
	ctx := context.Background()

	poller, err := clusters.BeginCreateOrUpdate(ctx, "rg-1", "k8s-tags", armcontainerservice.ManagedCluster{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"keep": to.Ptr("1")},
		Properties: &armcontainerservice.ManagedClusterProperties{
			DNSPrefix: to.Ptr("k8s-tags"),
			AgentPoolProfiles: []*armcontainerservice.ManagedClusterAgentPoolProfile{
				{
					Name:   to.Ptr("system"),
					Count:  to.Ptr[int32](1),
					VMSize: to.Ptr("Standard_DS2_v2"),
					Mode:   to.Ptr(armcontainerservice.AgentPoolModeSystem),
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("BeginCreateOrUpdate: %v", err)
	}
	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("CreateOrUpdate: %v", err)
	}

	patch := func(tags map[string]*string) map[string]*string {
		t.Helper()

		p, err := clusters.BeginUpdateTags(ctx, "rg-1", "k8s-tags", armcontainerservice.TagsObject{Tags: tags}, nil)
		if err != nil {
			t.Fatalf("BeginUpdateTags: %v", err)
		}
		if _, err := p.PollUntilDone(ctx, nil); err != nil {
			t.Fatalf("UpdateTags: %v", err)
		}

		got, err := clusters.Get(ctx, "rg-1", "k8s-tags", nil)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		return got.ManagedCluster.Tags
	}

	checkKept := func(tags map[string]*string) {
		t.Helper()
		if len(tags) != 1 || tags["keep"] == nil || *tags["keep"] != "1" {
			t.Fatalf("expected PATCH without tags to keep keep=1, got %v", tags)
		}
	}

	checkKept(patch(nil))
	checkKept(patch(map[string]*string{"keep": to.Ptr("1")}))

	if tags := patch(map[string]*string{}); len(tags) != 0 {
		t.Fatalf("expected empty tags object to clear tags, got %v", tags)
	}
}
