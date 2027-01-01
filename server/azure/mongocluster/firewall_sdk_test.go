package mongocluster_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/mongocluster/armmongocluster"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/providers/azure/mongocluster"
	mongoclustersrv "github.com/stackshy/cloudemu/v2/server/azure/mongocluster"
	"github.com/stackshy/cloudemu/v2/services/mongocluster/driver"
)

func newSDKClients(t *testing.T) (*armmongocluster.FirewallRulesClient, *armmongocluster.MongoClustersClient, *mongocluster.Mock) {
	t.Helper()

	mock := mongocluster.New(config.NewOptions())
	ts := httptest.NewTLSServer(mongoclustersrv.New(mock))
	t.Cleanup(ts.Close)

	opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}

	rules, err := armmongocluster.NewFirewallRulesClient("sub1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	clusters, err := armmongocluster.NewMongoClustersClient("sub1", sdkconfig.AzureCredential(), opts)
	if err != nil {
		t.Fatal(err)
	}

	return rules, clusters, mock
}

func putRule(ctx context.Context, c *armmongocluster.FirewallRulesClient, cluster, name, start, end string) (
	armmongocluster.FirewallRulesClientCreateOrUpdateResponse, error,
) {
	poller, err := c.BeginCreateOrUpdate(ctx, "rg1", cluster, name, armmongocluster.FirewallRule{
		Properties: &armmongocluster.FirewallRuleProperties{StartIPAddress: to.Ptr(start), EndIPAddress: to.Ptr(end)},
	}, nil)
	if err != nil {
		return armmongocluster.FirewallRulesClientCreateOrUpdateResponse{}, err
	}

	return poller.PollUntilDone(ctx, nil)
}

func wantSDKStatus(t *testing.T, err error, status int, op string) {
	t.Helper()

	var re *azcore.ResponseError
	if !errors.As(err, &re) || re.StatusCode != status {
		t.Errorf("%s: got %v, want status %d", op, err, status)
	}
}

func TestSDKFirewallRules(t *testing.T) {
	ctx := context.Background()
	rules, clusters, mock := newSDKClients(t)

	_, err := putRule(ctx, rules, "mc1", "office", "10.0.0.1", "10.0.0.9")
	wantSDKStatus(t, err, http.StatusNotFound, "rule on a missing cluster")

	if _, _, err := mock.CreateOrUpdateCluster(ctx, "sub1", "rg1", "mc1", "eastus", &driver.ClusterInput{}); err != nil {
		t.Fatal(err)
	}

	created, err := putRule(ctx, rules, "mc1", "office", "10.0.0.1", "10.0.0.9")
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}

	if *created.Properties.ProvisioningState != armmongocluster.ProvisioningStateSucceeded ||
		*created.Type != "Microsoft.DocumentDB/mongoClusters/firewallRules" {
		t.Errorf("created rule: %+v", created.FirewallRule)
	}

	if _, err := putRule(ctx, rules, "mc1", "office", "10.0.0.1", "10.0.0.50"); err != nil {
		t.Fatalf("update rule: %v", err)
	}

	got, err := rules.Get(ctx, "rg1", "mc1", "office", nil)
	if err != nil || *got.Properties.EndIPAddress != "10.0.0.50" {
		t.Fatalf("get rule: %+v %v", got, err)
	}

	_, err = putRule(ctx, rules, "mc1", "bad", "10.0.0.9", "10.0.0.1")
	wantSDKStatus(t, err, http.StatusBadRequest, "start above end")

	pager := rules.NewListByMongoClusterPager("rg1", "mc1", nil)

	page, err := pager.NextPage(ctx)
	if err != nil || len(page.Value) != 1 {
		t.Fatalf("list rules: %v %v", page.Value, err)
	}

	del, err := rules.BeginDelete(ctx, "rg1", "mc1", "office", nil)
	if err != nil {
		t.Fatalf("delete rule: %v", err)
	}

	if _, err := del.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("delete rule poll: %v", err)
	}

	_, err = rules.Get(ctx, "rg1", "mc1", "office", nil)
	wantSDKStatus(t, err, http.StatusNotFound, "get a deleted rule")

	delCluster, err := clusters.BeginDelete(ctx, "rg1", "mc1", nil)
	if err != nil {
		t.Fatalf("delete cluster: %v", err)
	}

	if _, err := delCluster.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("delete cluster poll: %v", err)
	}
}

// TestSDKRestoreFromMissingSourceIsNotFound checks the ARM error a real client
// sees, not only the status code: a restore from a source that does not exist is
// a 404 with a ResourceNotFound code, and no cluster is left behind (#2564).
func TestSDKRestoreFromMissingSourceIsNotFound(t *testing.T) {
	_, clusters, _ := newSDKClients(t)
	ctx := context.Background()

	body := armmongocluster.MongoCluster{
		Location: to.Ptr("westus2"),
		Properties: &armmongocluster.Properties{
			CreateMode: to.Ptr(armmongocluster.CreateModePointInTimeRestore),
			RestoreParameters: &armmongocluster.RestoreParameters{
				SourceResourceID: to.Ptr("/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.DocumentDB/mongoClusters/missing"),
			},
		},
	}

	_, err := clusters.BeginCreateOrUpdate(ctx, "rg1", "rs1", body, nil)
	if err == nil {
		t.Fatal("a restore from a missing source must fail")
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("error %v, want an azcore.ResponseError", err)
	}

	if respErr.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d, want %d", respErr.StatusCode, http.StatusNotFound)
	}

	if respErr.ErrorCode != "ResourceNotFound" {
		t.Fatalf("code %q, want ResourceNotFound", respErr.ErrorCode)
	}

	if _, err := clusters.Get(ctx, "rg1", "rs1", nil); err == nil {
		t.Fatal("a refused restore must not create the cluster")
	}
}

// TestSDKRestoreSourceMustBeAMongoClusterID checks the parser fix through a real
// client: an id in another provider namespace names an existing cluster, so a
// label-scanning parser accepted it and only this case catches that (#2564).
func TestSDKRestoreSourceMustBeAMongoClusterID(t *testing.T) {
	_, clusters, mock := newSDKClients(t)
	ctx := context.Background()

	if _, _, err := mock.CreateOrUpdateCluster(ctx, "sub1", "rg1", "source1", "westus2", &driver.ClusterInput{}); err != nil {
		t.Fatalf("create the source cluster: %v", err)
	}

	body := armmongocluster.MongoCluster{
		Location: to.Ptr("westus2"),
		Properties: &armmongocluster.Properties{
			CreateMode: to.Ptr(armmongocluster.CreateModePointInTimeRestore),
			RestoreParameters: &armmongocluster.RestoreParameters{
				SourceResourceID: to.Ptr("/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.Other/mongoClusters/source1"),
			},
		},
	}

	_, err := clusters.BeginCreateOrUpdate(ctx, "rg1", "rs1", body, nil)
	if err == nil {
		t.Fatal("a source id in another namespace must be refused")
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("error %v, want an azcore.ResponseError", err)
	}

	if respErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want %d", respErr.StatusCode, http.StatusBadRequest)
	}

	if respErr.ErrorCode != "InvalidParameter" {
		t.Fatalf("code %q, want InvalidParameter", respErr.ErrorCode)
	}

	if _, err := clusters.Get(ctx, "rg1", "rs1", nil); err == nil {
		t.Fatal("a refused restore must not create the cluster")
	} else if !errors.As(err, &respErr) || respErr.ErrorCode != "ResourceNotFound" {
		t.Fatalf("get after a refused restore: error %v, want code ResourceNotFound", err)
	}
}

// TestSDKRepeatedRestoreSucceedsAfterTheSourceIsDeleted keeps the request
// repeatable, the way Terraform repeats a PUT: once the target exists, the same
// restore request must still be accepted after the source is gone (#2564).
func TestSDKRepeatedRestoreSucceedsAfterTheSourceIsDeleted(t *testing.T) {
	_, clusters, mock := newSDKClients(t)
	ctx := context.Background()

	source, _, err := mock.CreateOrUpdateCluster(ctx, "sub1", "rg1", "source1", "westus2", &driver.ClusterInput{})
	if err != nil {
		t.Fatalf("create the source cluster: %v", err)
	}

	body := armmongocluster.MongoCluster{
		Location: to.Ptr("westus2"),
		Properties: &armmongocluster.Properties{
			CreateMode: to.Ptr(armmongocluster.CreateModePointInTimeRestore),
			RestoreParameters: &armmongocluster.RestoreParameters{
				SourceResourceID: to.Ptr(source.ARMID()),
			},
		},
	}

	if _, err := clusters.BeginCreateOrUpdate(ctx, "rg1", "rs1", body, nil); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if _, err := mock.DeleteCluster(ctx, "sub1", "rg1", "source1"); err != nil {
		t.Fatalf("delete the source cluster: %v", err)
	}

	if _, err := clusters.BeginCreateOrUpdate(ctx, "rg1", "rs1", body, nil); err != nil {
		t.Fatalf("repeat the same request after the source is gone: %v", err)
	}
}
