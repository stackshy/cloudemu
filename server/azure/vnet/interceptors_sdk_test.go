package vnet_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestGetKeepsOperationName: a rule for the operation a GET was always recorded
// as covers it, also where the provider reads with a method of its own.
func TestGetKeepsOperationName(t *testing.T) {
	rec, inj := recorder.New(config.RealClock{}), inject.NewInjector()
	cloud := cloudemu.NewAzure(config.WithInterceptors(rec, inj))
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{Network: cloud.VNet}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	ctx := t.Context()
	prefixes, _ := armnetwork.NewPublicIPPrefixesClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	nsgs, _ := armnetwork.NewSecurityGroupsClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))
	rules, _ := armnetwork.NewSecurityRulesClient("sub-1", sdkconfig.AzureCredential(), clientOpts(ts))

	prefix := mustBeginPrefix(t, ctx, prefixes, "rg-1", "prefix", armnetwork.PublicIPPrefix{
		Location:   to.Ptr("eastus"),
		SKU:        &armnetwork.PublicIPPrefixSKU{Name: to.Ptr(armnetwork.PublicIPPrefixSKUNameStandard)},
		Properties: &armnetwork.PublicIPPrefixPropertiesFormat{PrefixLength: to.Ptr[int32](30)},
	})
	if _, err := prefix.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	nsg, err := nsgs.BeginCreateOrUpdate(ctx, "rg-1", "nsg", armnetwork.SecurityGroup{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.SecurityGroupPropertiesFormat{SecurityRules: []*armnetwork.SecurityRule{{
			Name: to.Ptr("ssh"),
			Properties: &armnetwork.SecurityRulePropertiesFormat{
				Priority: to.Ptr[int32](100), Direction: to.Ptr(armnetwork.SecurityRuleDirectionInbound),
				Access: to.Ptr(armnetwork.SecurityRuleAccessAllow), Protocol: to.Ptr(armnetwork.SecurityRuleProtocolTCP),
				SourcePortRange: to.Ptr("*"), DestinationPortRange: to.Ptr("22"),
				SourceAddressPrefix: to.Ptr("*"), DestinationAddressPrefix: to.Ptr("*"),
			},
		}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := nsg.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	for operation, get := range map[string]func() error{
		"GetAzurePublicIPPrefix": func() error { _, err := prefixes.Get(ctx, "rg-1", "prefix", nil); return err },
		"GetAzureNSGMetadata":    func() error { _, err := rules.Get(ctx, "rg-1", "nsg", "ssh", nil); return err },
	} {
		t.Run(operation, func(t *testing.T) {
			rec.Reset()

			if err := get(); err != nil {
				t.Fatal(err)
			}

			if !slices.ContainsFunc(rec.Calls(), func(c recorder.Call) bool { return c.Operation == operation }) {
				t.Errorf("recorded %+v, want %s", rec.Calls(), operation)
			}

			inj.Set(inject.Rule{Native: "vnet", Operation: operation}, cerrors.New(cerrors.Unavailable, "injected fault"), inject.Always{})

			var re *azcore.ResponseError
			if err := get(); !errors.As(err, &re) || re.StatusCode != http.StatusServiceUnavailable {
				t.Errorf("GET = %v, want the injected fault", err)
			}
		})
	}
}
