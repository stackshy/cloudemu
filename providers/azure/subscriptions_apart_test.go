package azure_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	pdnsdriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestSubscriptionsKeepTheirOwnRecords: the same group and name in two
// subscriptions are two resources, and a library caller that names no
// subscription reaches the one that exists.
func TestSubscriptionsKeepTheirOwnRecords(t *testing.T) {
	p := azure.New(config.WithAzureSubscriptions("sub-a", "sub-b"))

	var (
		ctx  = context.Background()
		ctxA = scope.WithSubscription(ctx, "sub-a")
		ctxB = scope.WithSubscription(ctx, "sub-b")
	)

	put := func(ctx context.Context, who string) {
		tags := map[string]string{"who": who}

		_, _, err := p.PrivateDNS.CreateOrUpdatePrivateZone(ctx, "rg", "z.internal", pdnsdriver.PrivateZone{Tags: tags})
		noError(t, err)

		_, _, err = p.DataFactory.CreateOrUpdateFactory(ctx, dfdriver.FactoryConfig{
			ResourceGroup: "rg", Name: "adf", Location: "eastus", Tags: tags,
		})
		noError(t, err)

		p.VNet.PutAzureApplicationSecurityGroup(ctx, netdriver.AzureApplicationSecurityGroup{
			ResourceGroup: "rg", Name: "asg", Tags: tags,
		})
	}

	check := func(ctx context.Context, want string) {
		t.Helper()

		zone, err := p.PrivateDNS.GetPrivateZone(ctx, "rg", "z.internal")
		noError(t, err)

		factory, err := p.DataFactory.GetFactory(ctx, "rg", "adf")
		noError(t, err)

		asg, err := p.VNet.FindAzureApplicationSecurityGroup(ctx, "rg", "asg")
		noError(t, err)

		for kind, got := range map[string]string{"zone": zone.Tags["who"], "factory": factory.Tags["who"], "asg": asg.Tags["who"]} {
			if got != want {
				t.Errorf("%s: who=%q, want %q", kind, got, want)
			}
		}
	}

	put(ctxA, "a")
	put(ctxB, "b")
	check(ctxA, "a")
	check(ctxB, "b")

	noError(t, p.PrivateDNS.DeletePrivateZone(ctxB, "rg", "z.internal"))
	noError(t, p.DataFactory.DeleteFactory(ctxB, "rg", "adf"))

	if !p.VNet.DeleteAzureApplicationSecurityGroup(ctxB, "rg", "asg") {
		t.Error("asg of sub-b was not deleted")
	}

	check(ctxA, "a")
	check(ctx, "a")

	if _, err := p.DataFactory.GetFactory(ctxB, "rg", "adf"); !cerrors.IsNotFound(err) {
		t.Errorf("factory of sub-b after delete: %v, want NotFound", err)
	}
}

func noError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}
