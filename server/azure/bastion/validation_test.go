package bastion_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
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

func TestBastionRejectsNonIntegerScaleUnits(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()
	baseURL := ts.URL + "/subscriptions/" + testSub + "/resourceGroups/" + testRG +
		"/providers/Microsoft.Network/bastionHosts/"
	ipCfg := `[{"name":"ipconfig1","properties":{"subnet":{"id":"` + subnetID +
		`"},"publicIPAddress":{"id":"` + publicIPID + `"}}}]`

	cases := []struct {
		name string
		raw  string
	}{
		{name: "fractional-50.9", raw: "50.9"},
		{name: "fractional-0.5", raw: "0.5"},
		{name: "string", raw: `"two"`},
		{name: "zero", raw: "0"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := baseURL + tc.name + "?api-version=2023-09-01"
			body := `{"location":"eastus","sku":{"name":"Standard"},"properties":{"scaleUnits":` +
				tc.raw + `,"ipConfigurations":` + ipCfg + `}}`

			req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, strings.NewReader(body))
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}

			req.Header.Set("Content-Type", "application/json")

			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatalf("PUT %s: %v", tc.name, err)
			}
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}

			var errBody struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err = json.NewDecoder(resp.Body).Decode(&errBody); err != nil {
				t.Fatalf("decode error body: %v", err)
			}

			if errBody.Error.Code != "InvalidParameter" {
				t.Errorf("error.code = %q, want InvalidParameter", errBody.Error.Code)
			}

			getReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
			if err != nil {
				t.Fatalf("NewRequest GET: %v", err)
			}

			getResp, err := ts.Client().Do(getReq)
			if err != nil {
				t.Fatalf("GET %s: %v", tc.name, err)
			}
			defer func() { _ = getResp.Body.Close() }()

			if getResp.StatusCode != http.StatusNotFound {
				t.Errorf("GET after rejected PUT status = %d, want 404", getResp.StatusCode)
			}
		})
	}

	t.Run("null-defaults-to-2", func(t *testing.T) {
		url := baseURL + "null-units?api-version=2023-09-01"
		body := `{"location":"eastus","sku":{"name":"Standard"},"properties":{"scaleUnits":null,"ipConfigurations":` + ipCfg + `}}`

		req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, strings.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}

		req.Header.Set("Content-Type", "application/json")

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("PUT null: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status = %d, want 201", resp.StatusCode)
		}

		var got struct {
			Properties struct {
				ScaleUnits int `json:"scaleUnits"`
			} `json:"properties"`
		}
		if err = json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatalf("decode response: %v", err)
		}

		if got.Properties.ScaleUnits != 2 {
			t.Errorf("scaleUnits = %d, want 2", got.Properties.ScaleUnits)
		}
	})
}

func TestBastionUpdateTagsOnRestoredLegacySnapshot(t *testing.T) {
	ctx := context.Background()
	cloudP := cloudemu.NewAzure()

	const snapState = `{"hosts":{"` + testSub + `/` + testRG + `/legacy-bastion":{` +
		`"Name":"legacy-bastion","Subscription":"` + testSub + `","ResourceGroup":"` + testRG + `","Location":"eastus",` +
		`"Tags":{"old":"1"},"SKUName":"Standard","DNSName":"bst-legacy.bastion.azure.com",` +
		`"ScaleUnits":2,"IPConfigurations":null}}}`

	if err := cloudP.Bastion.Mock.Restore(ctx, snapshot.Segment{State: json.RawMessage(snapState)}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	srv := azureserver.New(azureserver.Drivers{
		Bastion:    cloudP.Bastion,
		Network:    cloudP.VNet,
		LB:         cloudP.LB,
		AppGateway: cloudP.AppGateway,
		Firewall:   cloudP.Firewall,
	})

	ts := httptest.NewTLSServer(srv)
	t.Cleanup(ts.Close)
	ensureRG(t, ts, testSub, testRG)

	c := bastionClient(t, ts)

	poller, err := c.BeginUpdateTags(ctx, testRG, "legacy-bastion",
		armnetwork.TagsObject{Tags: map[string]*string{"env": to.Ptr("prod")}}, nil)
	if err != nil {
		t.Fatalf("BeginUpdateTags: %v", err)
	}

	if _, err = poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("UpdateTags PollUntilDone: %v", err)
	}

	got, err := c.Get(ctx, testRG, "legacy-bastion", nil)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if len(got.Tags) != 1 || deref(got.Tags["env"]) != "prod" {
		t.Errorf("tags = %v, want only {env:prod}", got.Tags)
	}

	_, err = c.BeginCreateOrUpdate(ctx, testRG, "legacy-bastion",
		hostWith(armnetwork.BastionHostSKUNameStandard, &armnetwork.BastionHostPropertiesFormat{}), nil)

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != 400 || respErr.ErrorCode != "InvalidParameter" {
		t.Fatalf("PUT without ipConfigurations err = %v, want 400 InvalidParameter", err)
	}
}
