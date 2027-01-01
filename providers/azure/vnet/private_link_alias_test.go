package vnet_test

import (
	"context"
	"regexp"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/azure/vnet"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

func TestPrivateLinkServiceAliasStableAcrossReads(t *testing.T) {
	ctx := context.Background()
	m := vnet.New(config.NewOptions())

	stored := m.PutAzurePrivateLinkService(ctx, driver.AzurePrivateLinkService{
		Name:          "pls1",
		ResourceGroup: "rg1",
		Location:      "eastus",
	})

	wantPattern := regexp.MustCompile(`^pls1\.[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.eastus\.azure\.privatelinkservice$`)
	if !wantPattern.MatchString(stored.Alias) {
		t.Fatalf("stored.Alias = %q, want match %s", stored.Alias, wantPattern)
	}

	first, ok := m.GetAzurePrivateLinkService(ctx, "rg1", "pls1")
	if !ok {
		t.Fatal("first GetAzurePrivateLinkService returned not found")
	}

	second, ok := m.GetAzurePrivateLinkService(ctx, "rg1", "pls1")
	if !ok {
		t.Fatal("second GetAzurePrivateLinkService returned not found")
	}

	if first.Alias != stored.Alias || second.Alias != stored.Alias {
		t.Errorf("alias changed across reads: stored=%q first=%q second=%q", stored.Alias, first.Alias, second.Alias)
	}
}
