package bastion_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/azure/bastion"
	"github.com/stackshy/cloudemu/v2/services/bastion/driver"
)

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func newMock() *bastion.Mock {
	return bastion.New(config.NewOptions())
}

const bastionSubnet = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network/virtualNetworks/v/subnets/AzureBastionSubnet"

func ptr(b bool) *bool { return &b }

func validIPConfigs() []driver.BastionHostIPConfig {
	return []driver.BastionHostIPConfig{{Name: "c1", SubnetID: bastionSubnet}}
}

func TestCreateInjectsDefaults(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	stored, created, err := m.CreateOrUpdateBastionHost(ctx, "rg", "b1", driver.BastionHost{
		Location:         "eastus",
		IPConfigurations: validIPConfigs(),
	})
	requireNoError(t, err)

	if !created {
		t.Error("created = false, want true on first create")
	}

	if stored.SKUName != "Standard" {
		t.Errorf("sku = %q, want Standard default", stored.SKUName)
	}

	if stored.ScaleUnits != 2 {
		t.Errorf("scaleUnits = %d, want 2 default", stored.ScaleUnits)
	}

	if stored.ScaleUnitsSet {
		t.Error("scaleUnitsSet = true, want false on stored host")
	}

	if stored.DNSName == "" {
		t.Error("dnsName not generated")
	}
}

func TestCreateHonorsExplicitValues(t *testing.T) {
	m := newMock()

	stored, _, err := m.CreateOrUpdateBastionHost(context.Background(), "rg", "b1", driver.BastionHost{
		SKUName:          "Standard",
		ScaleUnits:       5,
		IPConfigurations: validIPConfigs(),
	})
	requireNoError(t, err)

	if stored.SKUName != "Standard" {
		t.Errorf("sku = %q, want Standard", stored.SKUName)
	}

	if stored.ScaleUnits != 5 {
		t.Errorf("scaleUnits = %d, want 5", stored.ScaleUnits)
	}

	basic, _, err := m.CreateOrUpdateBastionHost(context.Background(), "rg", "b2", driver.BastionHost{
		SKUName:          "Basic",
		ScaleUnits:       2,
		IPConfigurations: validIPConfigs(),
	})
	requireNoError(t, err)

	if basic.SKUName != "Basic" || basic.ScaleUnits != 2 {
		t.Errorf("basic = (%q, %d), want (Basic, 2)", basic.SKUName, basic.ScaleUnits)
	}
}

func TestDNSNameStableAcrossUpdate(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	first, _, err := m.CreateOrUpdateBastionHost(ctx, "rg", "b1", driver.BastionHost{
		ScaleUnits:       2,
		IPConfigurations: validIPConfigs(),
	})
	requireNoError(t, err)

	dns := first.DNSName

	second, created, err := m.CreateOrUpdateBastionHost(ctx, "rg", "b1", driver.BastionHost{
		ScaleUnits:       4,
		IPConfigurations: validIPConfigs(),
	})
	requireNoError(t, err)

	if created {
		t.Error("created = true on update, want false")
	}

	if second.DNSName != dns {
		t.Errorf("dnsName drifted on update: %q != %q", second.DNSName, dns)
	}
}

func TestDNSNameDeterministic(t *testing.T) {
	// Two independent stores must derive the same dnsName for the same identity.
	in := driver.BastionHost{IPConfigurations: validIPConfigs()}

	a, _, err := newMock().CreateOrUpdateBastionHost(context.Background(), "rg", "b1", in)
	requireNoError(t, err)

	b, _, err := newMock().CreateOrUpdateBastionHost(context.Background(), "rg", "b1", in)
	requireNoError(t, err)

	if a.DNSName != b.DNSName {
		t.Errorf("dnsName not deterministic: %q != %q", a.DNSName, b.DNSName)
	}

	// A different name must derive a different dnsName.
	c, _, err := newMock().CreateOrUpdateBastionHost(context.Background(), "rg", "b2", in)
	requireNoError(t, err)

	if a.DNSName == c.DNSName {
		t.Error("distinct hosts share a dnsName")
	}
}

func TestFlagsPreserved(t *testing.T) {
	m := newMock()

	stored, _, err := m.CreateOrUpdateBastionHost(context.Background(), "rg", "b1", driver.BastionHost{
		DisableCopyPaste: ptr(false),
		EnableTunneling:  ptr(true),
		IPConfigurations: validIPConfigs(),
	})
	requireNoError(t, err)

	if stored.DisableCopyPaste == nil || *stored.DisableCopyPaste {
		t.Errorf("disableCopyPaste = %v, want explicit false", stored.DisableCopyPaste)
	}

	if stored.EnableTunneling == nil || !*stored.EnableTunneling {
		t.Errorf("enableTunneling = %v, want true", stored.EnableTunneling)
	}

	// Unset flag stays nil (the wire layer, not the store, projects it to false).
	if stored.EnableFileCopy != nil {
		t.Errorf("unset enableFileCopy = %v, want nil", stored.EnableFileCopy)
	}
}

func TestClonePreventsAliasing(t *testing.T) {
	m := newMock()

	in := driver.BastionHost{
		Tags:             map[string]string{"env": "prod"},
		IPConfigurations: []driver.BastionHostIPConfig{{Name: "c1", SubnetID: bastionSubnet}},
		DisableCopyPaste: ptr(true),
	}
	_, _, err := m.CreateOrUpdateBastionHost(context.Background(), "rg", "b1", in)
	requireNoError(t, err)

	// Mutating the caller's inputs must not touch the store.
	in.Tags["env"] = "dev"
	in.IPConfigurations[0].SubnetID = "mutated"
	*in.DisableCopyPaste = false

	got, err := m.GetBastionHost(context.Background(), "rg", "b1")
	requireNoError(t, err)

	if got.Tags["env"] != "prod" {
		t.Errorf("tag aliased: %q", got.Tags["env"])
	}

	if got.IPConfigurations[0].SubnetID != bastionSubnet {
		t.Errorf("ipconfig aliased: %q", got.IPConfigurations[0].SubnetID)
	}

	if got.DisableCopyPaste == nil || !*got.DisableCopyPaste {
		t.Errorf("flag pointer aliased: %v", got.DisableCopyPaste)
	}
}

func TestGetNotFound(t *testing.T) {
	_, err := newMock().GetBastionHost(context.Background(), "rg", "missing")
	if !cerrors.IsNotFound(err) {
		t.Errorf("err = %v, want NotFound", err)
	}
}

func TestCreateRequiresName(t *testing.T) {
	_, _, err := newMock().CreateOrUpdateBastionHost(context.Background(), "rg", "", driver.BastionHost{})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("err = %v, want InvalidArgument", err)
	}
}

func TestDelete(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdateBastionHost(ctx, "rg", "b1", driver.BastionHost{IPConfigurations: validIPConfigs()})
	requireNoError(t, err)

	requireNoError(t, m.DeleteBastionHost(ctx, "rg", "b1"))

	if err = m.DeleteBastionHost(ctx, "rg", "b1"); !cerrors.IsNotFound(err) {
		t.Errorf("second delete err = %v, want NotFound", err)
	}
}

func TestListScopedAndSorted(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	for _, n := range []string{"b-c", "b-a", "b-b"} {
		_, _, err := m.CreateOrUpdateBastionHost(ctx, "rg1", n, driver.BastionHost{IPConfigurations: validIPConfigs()})
		requireNoError(t, err)
	}

	_, _, err := m.CreateOrUpdateBastionHost(ctx, "rg2", "other", driver.BastionHost{IPConfigurations: validIPConfigs()})
	requireNoError(t, err)

	scoped, err := m.ListBastionHosts(ctx, "rg1")
	requireNoError(t, err)

	if len(scoped) != 3 {
		t.Fatalf("rg1 list len = %d, want 3", len(scoped))
	}

	want := []string{"b-a", "b-b", "b-c"}
	for i := range want {
		if scoped[i].Name != want[i] {
			t.Errorf("list[%d] = %q, want %q", i, scoped[i].Name, want[i])
		}
	}

	all, err := m.ListBastionHosts(ctx, "")
	requireNoError(t, err)

	if len(all) != 4 {
		t.Errorf("subscription-wide list len = %d, want 4", len(all))
	}
}

func TestCreateNeedsTheBastionSubnet(t *testing.T) {
	m := newMock()

	_, _, err := m.CreateOrUpdateBastionHost(context.Background(), "rg", "b1", driver.BastionHost{
		IPConfigurations: []driver.BastionHostIPConfig{{Name: "c1", SubnetID: "/x/subnets/default"}},
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Errorf("create in another subnet = %v, want InvalidArgument", err)
	}
}

func TestCreateRejectsInvalidSKUAndSettings(t *testing.T) {
	cases := map[string]driver.BastionHost{
		"unknown sku": {
			SKUName:          "Ultra",
			IPConfigurations: validIPConfigs(),
		},
		"standard scaleUnits explicit 0": {
			SKUName:          "Standard",
			ScaleUnits:       0,
			ScaleUnitsSet:    true,
			IPConfigurations: validIPConfigs(),
		},
		"standard scaleUnits 1": {
			SKUName:          "Standard",
			ScaleUnits:       1,
			IPConfigurations: validIPConfigs(),
		},
		"standard scaleUnits negative": {
			SKUName:          "Standard",
			ScaleUnits:       -1,
			IPConfigurations: validIPConfigs(),
		},
		"standard scaleUnits 51": {
			SKUName:          "Standard",
			ScaleUnits:       51,
			IPConfigurations: validIPConfigs(),
		},
		"standard scaleUnits 99": {
			SKUName:          "Standard",
			ScaleUnits:       99,
			IPConfigurations: validIPConfigs(),
		},
		"premium scaleUnits 1": {
			SKUName:          "Premium",
			ScaleUnits:       1,
			IPConfigurations: validIPConfigs(),
		},
		"premium scaleUnits 51": {
			SKUName:          "Premium",
			ScaleUnits:       51,
			IPConfigurations: validIPConfigs(),
		},
		"basic scaleUnits 5": {
			SKUName:          "Basic",
			ScaleUnits:       5,
			IPConfigurations: validIPConfigs(),
		},
		"basic scaleUnits 1": {
			SKUName:          "Basic",
			ScaleUnits:       1,
			IPConfigurations: validIPConfigs(),
		},
		"basic scaleUnits 99": {
			SKUName:          "Basic",
			ScaleUnits:       99,
			IPConfigurations: validIPConfigs(),
		},
		"developer scaleUnits 5": {
			SKUName:    "Developer",
			ScaleUnits: 5,
		},
		"basic enableTunneling": {
			SKUName:          "Basic",
			EnableTunneling:  ptr(true),
			IPConfigurations: validIPConfigs(),
		},
		"basic enableShareableLink": {
			SKUName:             "Basic",
			EnableShareableLink: ptr(true),
			IPConfigurations:    validIPConfigs(),
		},
		"basic enableIpConnect": {
			SKUName:          "Basic",
			EnableIPConnect:  ptr(true),
			IPConfigurations: validIPConfigs(),
		},
		"basic enableFileCopy": {
			SKUName:          "Basic",
			EnableFileCopy:   ptr(true),
			IPConfigurations: validIPConfigs(),
		},
		"basic disableCopyPaste": {
			SKUName:          "Basic",
			DisableCopyPaste: ptr(true),
			IPConfigurations: validIPConfigs(),
		},
		"developer enableTunneling": {
			SKUName:         "Developer",
			EnableTunneling: ptr(true),
		},
		"developer enableShareableLink": {
			SKUName:             "Developer",
			EnableShareableLink: ptr(true),
		},
		"standard sessionRecording": {
			SKUName:          "Standard",
			OtherProps:       map[string]any{"enableSessionRecording": true},
			IPConfigurations: validIPConfigs(),
		},
		"basic sessionRecording": {
			SKUName:          "Basic",
			OtherProps:       map[string]any{"enableSessionRecording": true},
			IPConfigurations: validIPConfigs(),
		},
		"standard privateOnly": {
			SKUName:          "Standard",
			OtherProps:       map[string]any{"enablePrivateOnlyBastion": true},
			IPConfigurations: validIPConfigs(),
		},
		"basic privateOnly": {
			SKUName:          "Basic",
			OtherProps:       map[string]any{"enablePrivateOnlyBastion": true},
			IPConfigurations: validIPConfigs(),
		},
		"default missing ipConfigurations": {},
		"basic missing ipConfigurations":   {SKUName: "Basic"},
		"standard missing ipConfigurations": {
			SKUName: "Standard",
		},
		"premium missing ipConfigurations": {
			SKUName: "Premium",
		},
	}

	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := newMock().CreateOrUpdateBastionHost(context.Background(), "rg", "b1", in)
			if !cerrors.IsInvalidArgument(err) {
				t.Fatalf("err = %v, want InvalidArgument", err)
			}
		})
	}
}

func TestCreateAcceptsValidSKUConfigurations(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name      string
		host      driver.BastionHost
		wantSKU   string
		wantUnits int
	}{
		{
			name: "developer without ipConfigurations",
			host: driver.BastionHost{
				SKUName:        "Developer",
				EnableKerberos: ptr(true),
			},
			wantSKU:   "Developer",
			wantUnits: 2,
		},
		{
			name: "basic with false standard flags and kerberos",
			host: driver.BastionHost{
				SKUName:             "Basic",
				ScaleUnits:          2,
				EnableTunneling:     ptr(false),
				EnableShareableLink: ptr(false),
				DisableCopyPaste:    ptr(false),
				EnableKerberos:      ptr(true),
				IPConfigurations:    validIPConfigs(),
			},
			wantSKU:   "Basic",
			wantUnits: 2,
		},
		{
			name: "standard max scale and all standard features",
			host: driver.BastionHost{
				SKUName:             "Standard",
				ScaleUnits:          50,
				EnableTunneling:     ptr(true),
				EnableShareableLink: ptr(true),
				EnableIPConnect:     ptr(true),
				EnableFileCopy:      ptr(true),
				DisableCopyPaste:    ptr(true),
				IPConfigurations:    validIPConfigs(),
			},
			wantSKU:   "Standard",
			wantUnits: 50,
		},
		{
			name: "premium with premium features",
			host: driver.BastionHost{
				SKUName:          "Premium",
				ScaleUnits:       50,
				OtherProps:       map[string]any{"enableSessionRecording": true, "enablePrivateOnlyBastion": true},
				IPConfigurations: validIPConfigs(),
			},
			wantSKU:   "Premium",
			wantUnits: 50,
		},
		{
			name: "case insensitive sku normalization",
			host: driver.BastionHost{
				SKUName:          "standard",
				IPConfigurations: validIPConfigs(),
			},
			wantSKU:   "Standard",
			wantUnits: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stored, _, err := newMock().CreateOrUpdateBastionHost(ctx, "rg", "b1", tc.host)
			requireNoError(t, err)

			if stored.SKUName != tc.wantSKU || stored.ScaleUnits != tc.wantUnits {
				t.Errorf("got (%q, %d), want (%q, %d)", stored.SKUName, stored.ScaleUnits, tc.wantSKU, tc.wantUnits)
			}
		})
	}
}

func TestInvalidUpdatePreservesExistingHost(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, _, err := m.CreateOrUpdateBastionHost(ctx, "rg", "b1", driver.BastionHost{
		SKUName:          "Standard",
		ScaleUnits:       4,
		IPConfigurations: validIPConfigs(),
	})
	requireNoError(t, err)

	_, _, err = m.CreateOrUpdateBastionHost(ctx, "rg", "b1", driver.BastionHost{
		SKUName:          "Standard",
		ScaleUnits:       99,
		IPConfigurations: validIPConfigs(),
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("invalid update err = %v, want InvalidArgument", err)
	}

	got, err := m.GetBastionHost(ctx, "rg", "b1")
	requireNoError(t, err)

	if got.ScaleUnits != 4 {
		t.Errorf("scaleUnits = %d after rejected update, want 4", got.ScaleUnits)
	}
}

func TestUpdateBastionHostTags(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	if _, err := m.UpdateBastionHostTags(ctx, "rg", "missing", map[string]string{"a": "1"}); !cerrors.IsNotFound(err) {
		t.Fatalf("missing host err = %v, want NotFound", err)
	}

	_, _, err := m.CreateOrUpdateBastionHost(ctx, "rg", "b1", driver.BastionHost{
		SKUName:          "Standard",
		ScaleUnits:       4,
		Tags:             map[string]string{"env": "prod", "team": "net"},
		IPConfigurations: validIPConfigs(),
	})
	requireNoError(t, err)

	// nil tags leaves existing tags untouched.
	got, err := m.UpdateBastionHostTags(ctx, "rg", "b1", nil)
	requireNoError(t, err)

	if len(got.Tags) != 2 || got.Tags["env"] != "prod" || got.Tags["team"] != "net" {
		t.Fatalf("nil update tags = %v, want {env:prod team:net}", got.Tags)
	}

	// Non-nil map replaces tags wholesale; mutating caller input or returned map
	// must not affect stored state.
	input := map[string]string{"env": "dev"}
	got, err = m.UpdateBastionHostTags(ctx, "rg", "b1", input)
	requireNoError(t, err)

	input["env"] = "mutated-input"
	got.Tags["env"] = "mutated-output"

	stored, err := m.GetBastionHost(ctx, "rg", "b1")
	requireNoError(t, err)

	if len(stored.Tags) != 1 || stored.Tags["env"] != "dev" {
		t.Fatalf("stored tags = %v, want only {env:dev}", stored.Tags)
	}

	if stored.ScaleUnits != 4 {
		t.Errorf("scaleUnits = %d, want 4", stored.ScaleUnits)
	}

	// Empty non-nil map clears all tags.
	got, err = m.UpdateBastionHostTags(ctx, "rg", "b1", map[string]string{})
	requireNoError(t, err)

	if len(got.Tags) != 0 {
		t.Fatalf("empty update tags = %v, want empty", got.Tags)
	}

	stored, err = m.GetBastionHost(ctx, "rg", "b1")
	requireNoError(t, err)

	if len(stored.Tags) != 0 {
		t.Fatalf("stored tags after clear = %v, want empty", stored.Tags)
	}
}

func TestUpdateTagsOnRestoredLegacySnapshot(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	const snapState = `{"hosts":{` +
		`"123456789012/rg/std-no-ip":{"Name":"std-no-ip","ResourceGroup":"rg","Subscription":"123456789012","SKUName":"Standard",` +
		`"DNSName":"std.bastion.azure.com","ScaleUnits":2,"Tags":{"old":"1"},"IPConfigurations":null},` +
		`"123456789012/rg/legacy-ultra":{"Name":"legacy-ultra","ResourceGroup":"rg","Subscription":"123456789012","SKUName":"Ultra",` +
		`"DNSName":"ultra.bastion.azure.com","ScaleUnits":0,"Tags":{"old":"1"},"IPConfigurations":null}` +
		`}}`

	requireNoError(t, m.Restore(ctx, snapshot.Segment{State: json.RawMessage(snapState)}))

	for _, tc := range []struct {
		name      string
		wantSKU   string
		wantUnits int
		wantDNS   string
	}{
		{name: "std-no-ip", wantSKU: "Standard", wantUnits: 2, wantDNS: "std.bastion.azure.com"},
		{name: "legacy-ultra", wantSKU: "Ultra", wantUnits: 0, wantDNS: "ultra.bastion.azure.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.UpdateBastionHostTags(ctx, "rg", tc.name, map[string]string{"env": "dev"})
			requireNoError(t, err)

			if len(got.Tags) != 1 || got.Tags["env"] != "dev" {
				t.Errorf("tags = %v, want only {env:dev}", got.Tags)
			}

			if got.SKUName != tc.wantSKU || got.ScaleUnits != tc.wantUnits || got.DNSName != tc.wantDNS {
				t.Errorf("got (%q, %d, %q), want (%q, %d, %q)",
					got.SKUName, got.ScaleUnits, got.DNSName, tc.wantSKU, tc.wantUnits, tc.wantDNS)
			}
		})
	}

	_, _, err := m.CreateOrUpdateBastionHost(ctx, "rg", "std-no-ip", driver.BastionHost{
		SKUName:    "Standard",
		ScaleUnits: 3,
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("settings change without ipConfigurations err = %v, want InvalidArgument", err)
	}
}
