package bastion_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
)

func hostWith(sku armnetwork.BastionHostSKUName, props *armnetwork.BastionHostPropertiesFormat) armnetwork.BastionHost {
	return armnetwork.BastionHost{
		Location:   to.Ptr("eastus"),
		SKU:        &armnetwork.SKU{Name: to.Ptr(sku)},
		Properties: props,
	}
}

func TestBastionRejectsInvalidSettings(t *testing.T) {
	ts := newServer(t)
	c := bastionClient(t, ts)
	ctx := context.Background()

	cases := map[string]armnetwork.BastionHost{
		"standard scaleUnits 99": hostWith(armnetwork.BastionHostSKUNameStandard, &armnetwork.BastionHostPropertiesFormat{
			ScaleUnits:       to.Ptr(int32(99)),
			IPConfigurations: minimalIPConfigs(),
		}),
		"standard scaleUnits 1": hostWith(armnetwork.BastionHostSKUNameStandard, &armnetwork.BastionHostPropertiesFormat{
			ScaleUnits:       to.Ptr(int32(1)),
			IPConfigurations: minimalIPConfigs(),
		}),
		"basic scaleUnits 5": hostWith(armnetwork.BastionHostSKUNameBasic, &armnetwork.BastionHostPropertiesFormat{
			ScaleUnits:       to.Ptr(int32(5)),
			IPConfigurations: minimalIPConfigs(),
		}),
		"basic enableTunneling": hostWith(armnetwork.BastionHostSKUNameBasic, &armnetwork.BastionHostPropertiesFormat{
			EnableTunneling:  to.Ptr(true),
			IPConfigurations: minimalIPConfigs(),
		}),
		"basic enableShareableLink": hostWith(armnetwork.BastionHostSKUNameBasic, &armnetwork.BastionHostPropertiesFormat{
			EnableShareableLink: to.Ptr(true),
			IPConfigurations:    minimalIPConfigs(),
		}),
		"basic enableIpConnect": hostWith(armnetwork.BastionHostSKUNameBasic, &armnetwork.BastionHostPropertiesFormat{
			EnableIPConnect:  to.Ptr(true),
			IPConfigurations: minimalIPConfigs(),
		}),
		"basic enableFileCopy": hostWith(armnetwork.BastionHostSKUNameBasic, &armnetwork.BastionHostPropertiesFormat{
			EnableFileCopy:   to.Ptr(true),
			IPConfigurations: minimalIPConfigs(),
		}),
		"basic disableCopyPaste": hostWith(armnetwork.BastionHostSKUNameBasic, &armnetwork.BastionHostPropertiesFormat{
			DisableCopyPaste: to.Ptr(true),
			IPConfigurations: minimalIPConfigs(),
		}),
		"unknown sku": hostWith(armnetwork.BastionHostSKUName("Ultra"), &armnetwork.BastionHostPropertiesFormat{
			IPConfigurations: minimalIPConfigs(),
		}),
		"standard without ipConfigurations": hostWith(armnetwork.BastionHostSKUNameStandard, &armnetwork.BastionHostPropertiesFormat{}),
		"basic without ipConfigurations":    hostWith(armnetwork.BastionHostSKUNameBasic, &armnetwork.BastionHostPropertiesFormat{}),
		"premium without ipConfigurations":  hostWith(armnetwork.BastionHostSKUName("Premium"), &armnetwork.BastionHostPropertiesFormat{}),
	}

	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := c.BeginCreateOrUpdate(ctx, testRG, "bad-bastion", body, nil)

			var respErr *azcore.ResponseError
			if !errors.As(err, &respErr) {
				t.Fatalf("want ResponseError, got %v", err)
			}

			if respErr.StatusCode != 400 || respErr.ErrorCode != "InvalidParameter" {
				t.Errorf("got %d %s, want 400 InvalidParameter", respErr.StatusCode, respErr.ErrorCode)
			}
		})
	}
}

func TestBastionAcceptsDeveloperWithoutIPConfigurations(t *testing.T) {
	ts := newServer(t)
	c := bastionClient(t, ts)

	body := hostWith(armnetwork.BastionHostSKUName("Developer"), &armnetwork.BastionHostPropertiesFormat{})
	createHost(t, c, "bastion-dev", body)

	got, err := c.Get(context.Background(), testRG, "bastion-dev", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.SKU == nil || got.SKU.Name == nil || string(*got.SKU.Name) != "Developer" {
		t.Errorf("sku = %v, want Developer", got.SKU)
	}

	if got.Properties.ScaleUnits == nil || *got.Properties.ScaleUnits != 2 {
		t.Errorf("scaleUnits = %v, want 2", got.Properties.ScaleUnits)
	}
}

func TestBastionAcceptsValidBasicAndPremium(t *testing.T) {
	ts := newServer(t)
	c := bastionClient(t, ts)

	basic := createHost(t, c, "bastion-basic", hostWith(armnetwork.BastionHostSKUNameBasic, &armnetwork.BastionHostPropertiesFormat{
		ScaleUnits:       to.Ptr(int32(2)),
		IPConfigurations: minimalIPConfigs(),
	}))
	if basic.SKU == nil || basic.SKU.Name == nil || string(*basic.SKU.Name) != "Basic" {
		t.Errorf("basic sku = %v, want Basic", basic.SKU)
	}

	premium := createHost(t, c, "bastion-prem", hostWith(armnetwork.BastionHostSKUName("Premium"), &armnetwork.BastionHostPropertiesFormat{
		ScaleUnits:       to.Ptr(int32(10)),
		IPConfigurations: minimalIPConfigs(),
	}))
	if premium.SKU == nil || premium.SKU.Name == nil || string(*premium.SKU.Name) != "Premium" {
		t.Errorf("premium sku = %v, want Premium", premium.SKU)
	}

	if premium.Properties.ScaleUnits == nil || *premium.Properties.ScaleUnits != 10 {
		t.Errorf("premium scaleUnits = %v, want 10", premium.Properties.ScaleUnits)
	}
}

func TestBastionExplicitScaleUnitsZeroRejected(t *testing.T) {
	ts := newServer(t)
	c := bastionClient(t, ts)

	host := hostWith(armnetwork.BastionHostSKUNameStandard, &armnetwork.BastionHostPropertiesFormat{
		ScaleUnits:       to.Ptr(int32(0)),
		IPConfigurations: minimalIPConfigs(),
	})

	poller, err := c.BeginCreateOrUpdate(context.Background(), testRG, "zero-units", host, nil)
	if err == nil {
		_, err = poller.PollUntilDone(context.Background(), nil)
	}

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != 400 || respErr.ErrorCode != "InvalidParameter" {
		t.Fatalf("scaleUnits 0 err = %v, want 400 InvalidParameter", err)
	}
}

func TestBastionOmittedScaleUnitsDefaultsToTwo(t *testing.T) {
	ts := newServer(t)
	c := bastionClient(t, ts)

	host := hostWith(armnetwork.BastionHostSKUNameStandard, &armnetwork.BastionHostPropertiesFormat{
		IPConfigurations: minimalIPConfigs(),
	})

	got := createHost(t, c, "omitted-units", host)
	if got.Properties == nil || got.Properties.ScaleUnits == nil || *got.Properties.ScaleUnits != 2 {
		t.Fatalf("scaleUnits = %v, want 2", got.Properties)
	}
}
