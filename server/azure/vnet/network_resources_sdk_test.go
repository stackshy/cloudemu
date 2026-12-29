package vnet_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// Network watchers: one per region, create 201 / update 200, UpdateTags
// replaces tags, delete then 404.
func TestSDKNetworkWatchers(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	c, _ := armnetwork.NewWatchersClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	var raw *http.Response

	if _, err := c.CreateOrUpdate(runtime.WithCaptureResponse(ctx, &raw), "rg-1", "nw",
		armnetwork.Watcher{Location: to.Ptr("eastus"), Tags: map[string]*string{"a": to.Ptr("1")}}, nil); err != nil {
		t.Fatal(err)
	}

	if raw.StatusCode != http.StatusCreated {
		t.Fatalf("create status %d, want 201", raw.StatusCode)
	}

	if _, err := c.CreateOrUpdate(runtime.WithCaptureResponse(ctx, &raw), "rg-1", "nw",
		armnetwork.Watcher{Location: to.Ptr("eastus")}, nil); err != nil || raw.StatusCode != http.StatusOK {
		t.Fatalf("replace: %v status %d", err, raw.StatusCode)
	}

	_, err := c.CreateOrUpdate(ctx, "rg-1", "nw2", armnetwork.Watcher{Location: to.Ptr("eastus")}, nil)
	if err == nil || errCode(t, err) != "NetworkWatcherCountLimitReached" {
		t.Fatalf("second watcher in region: %v", err)
	}

	if _, err := c.CreateOrUpdate(ctx, "rg-1", "nw-west", armnetwork.Watcher{Location: to.Ptr("westus")}, nil); err != nil {
		t.Fatalf("watcher in another region: %v", err)
	}

	got, err := c.UpdateTags(ctx, "rg-1", "nw", armnetwork.TagsObject{Tags: map[string]*string{"b": to.Ptr("2")}}, nil)
	if err != nil || len(got.Tags) != 1 || *got.Tags["b"] != "2" {
		t.Fatalf("UpdateTags = %v, %v", got.Tags, err)
	}

	page, err := c.NewListAllPager(nil).NextPage(ctx)
	if err != nil || len(page.Value) != 2 {
		t.Fatalf("list all = %d, %v", len(page.Value), err)
	}

	p, err := c.BeginDelete(ctx, "rg-1", "nw", nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Get(ctx, "rg-1", "nw", nil); err == nil || errCode(t, err) != "ResourceNotFound" {
		t.Fatalf("get after delete: %v", err)
	}
}

// DDoS protection plans report a resourceGuid kept across updates.
func TestSDKDdosProtectionPlans(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	c, _ := armnetwork.NewDdosProtectionPlansClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	put := func(tags map[string]*string) armnetwork.DdosProtectionPlan {
		p, err := c.BeginCreateOrUpdate(ctx, "rg-1", "ddos", armnetwork.DdosProtectionPlan{Location: to.Ptr("eastus"), Tags: tags}, nil)
		if err != nil {
			t.Fatal(err)
		}

		res, err := p.PollUntilDone(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}

		return res.DdosProtectionPlan
	}

	first := put(nil)
	second := put(map[string]*string{"env": to.Ptr("prod")})

	if first.Properties.ResourceGUID == nil || *first.Properties.ResourceGUID != *second.Properties.ResourceGUID {
		t.Fatalf("resourceGuid changed: %v -> %v", first.Properties.ResourceGUID, second.Properties.ResourceGUID)
	}

	if *second.Tags["env"] != "prod" {
		t.Fatalf("tags = %v", second.Tags)
	}
}

// Virtual WANs get ARM's defaults and reject an unknown type.
func TestSDKVirtualWans(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	c, _ := armnetwork.NewVirtualWansClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	p, err := c.BeginCreateOrUpdate(ctx, "rg-1", "wan", armnetwork.VirtualWAN{Location: to.Ptr("eastus")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := p.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	props := res.Properties
	if *props.Type != "Standard" || !*props.AllowBranchToBranchTraffic || *props.DisableVPNEncryption ||
		*props.Office365LocalBreakoutCategory != armnetwork.OfficeTrafficCategoryNone {
		t.Fatalf("defaults = %+v", props)
	}

	_, err = c.BeginCreateOrUpdate(ctx, "rg-1", "wan2", armnetwork.VirtualWAN{
		Location: to.Ptr("eastus"), Properties: &armnetwork.VirtualWanProperties{Type: to.Ptr("Premium")},
	}, nil)
	if err == nil || errCode(t, err) != "InvalidParameter" {
		t.Fatalf("bad type: %v", err)
	}
}

// IP groups accept addresses, CIDRs and ranges and refuse anything else.
func TestSDKIPGroups(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	c, _ := armnetwork.NewIPGroupsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	put := func(name string, addrs ...string) (armnetwork.IPGroup, error) {
		list := make([]*string, 0, len(addrs))
		for _, a := range addrs {
			list = append(list, to.Ptr(a))
		}

		p, err := c.BeginCreateOrUpdate(ctx, "rg-1", name, armnetwork.IPGroup{
			Location: to.Ptr("eastus"), Properties: &armnetwork.IPGroupPropertiesFormat{IPAddresses: list},
		}, nil)
		if err != nil {
			return armnetwork.IPGroup{}, err
		}

		res, err := p.PollUntilDone(ctx, nil)

		return res.IPGroup, err
	}

	g, err := put("g", "10.0.0.0/24", "1.2.3.4", "10.1.0.1-10.1.0.9")
	if err != nil || len(g.Properties.IPAddresses) != 3 {
		t.Fatalf("valid group = %v, %v", g.Properties, err)
	}

	if _, err := put("bad", "10.0.0.0/24", "not-an-ip"); err == nil || errCode(t, err) != "InvalidParameter" {
		t.Fatalf("invalid entry: %v", err)
	}

	got, err := c.UpdateGroups(ctx, "rg-1", "g", armnetwork.TagsObject{Tags: map[string]*string{"k": to.Ptr("v")}}, nil)
	if err != nil || *got.Tags["k"] != "v" || len(got.Properties.IPAddresses) != 3 {
		t.Fatalf("UpdateGroups = %+v, %v", got, err)
	}
}

// Service endpoint policies stamp an id on each inline definition.
func TestSDKServiceEndpointPolicies(t *testing.T) {
	ts := newParityServer(t)
	ctx := context.Background()
	c, _ := armnetwork.NewServiceEndpointPoliciesClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	p, err := c.BeginCreateOrUpdate(ctx, "rg-1", "sep", armnetwork.ServiceEndpointPolicy{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.ServiceEndpointPolicyPropertiesFormat{
			ServiceEndpointPolicyDefinitions: []*armnetwork.ServiceEndpointPolicyDefinition{{
				Name: to.Ptr("storage"),
				Properties: &armnetwork.ServiceEndpointPolicyDefinitionPropertiesFormat{
					Service:          to.Ptr("Microsoft.Storage"),
					ServiceResources: []*string{to.Ptr("/subscriptions/sub-1")},
				},
			}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := p.PollUntilDone(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	def := res.Properties.ServiceEndpointPolicyDefinitions[0]
	if def.ID == nil || *def.ID != *res.ID+"/serviceEndpointPolicyDefinitions/storage" || *def.Properties.Service != "Microsoft.Storage" {
		t.Fatalf("definition = %+v", def)
	}

	if res.Properties.ResourceGUID == nil || *res.Properties.ResourceGUID == "" {
		t.Fatal("no resourceGuid")
	}
}
