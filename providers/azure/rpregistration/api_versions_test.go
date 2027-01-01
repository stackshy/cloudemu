package rpregistration

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/rpregistration/driver"
)

func TestCatalogIsWellFormed(t *testing.T) {
	all := New().ListProviders()
	if len(all) < 200 {
		t.Fatalf("%d resource providers, want the whole catalog", len(all))
	}

	for _, p := range all {
		if len(p.ResourceTypes) == 0 || (p.State != driver.StateRegistered && p.State != driver.StateNotRegistered) {
			t.Errorf("%s: %d types, state %q", p.Namespace, len(p.ResourceTypes), p.State)
		}

		for _, rt := range p.ResourceTypes {
			if rt.Name == "" || strings.ContainsAny(rt.Name, "{} ") || len(rt.APIVersions) == 0 || len(rt.Locations) == 0 {
				t.Errorf("%s: incomplete type %+v", p.Namespace, rt)
			}

			if !slices.IsSortedFunc(rt.APIVersions, func(a, b string) int { return strings.Compare(b, a) }) {
				t.Errorf("%s/%s: versions are not newest first: %v", p.Namespace, rt.Name, rt.APIVersions)
			}
		}
	}
}

// TestProviderIsACopy: a caller that changes what it got does not change the
// catalog every provider shares.
func TestProviderIsACopy(t *testing.T) {
	m := New()

	p, ok := m.GetProvider("microsoft.eventhub")
	if !ok || p.Namespace != "Microsoft.EventHub" || p.State != driver.StateNotRegistered {
		t.Fatalf("Microsoft.EventHub: %+v %v", p, ok)
	}

	p.ResourceTypes[0].APIVersions[0], p.ResourceTypes[0].Name = "changed", "changed"

	if again, _ := m.GetProvider("Microsoft.EventHub"); again.ResourceTypes[0].Name == "changed" ||
		again.ResourceTypes[0].APIVersions[0] == "changed" {
		t.Error("a change of the result reached the catalog")
	}

	if _, ok := m.GetProvider("Microsoft.Nope"); ok {
		t.Error("Microsoft.Nope is in the catalog")
	}
}

func TestCheckAPIVersion(t *testing.T) {
	m := New()

	for _, tc := range []struct{ namespace, typ, version, reason string }{
		{"Microsoft.Network", "virtualNetworks", "2023-09-01", ""},
		{"microsoft.network", "virtualnetworks/SUBNETS", "2023-09-01", ""},
		{"Microsoft.Network", "virtualNetworks", "2021-05-01-Preview", ""},
		{"Microsoft.Network", "virtualNetworks", "2099-01-01", ""},
		{"Microsoft.Storage", "storageAccounts/listKeys", "2023-01-01", ""}, // an action has the versions of its resource
		{"Microsoft.Resources", "resourceGroups", "2021-04-01", ""},
		{"Microsoft.Compute", "locations/operationStatuses", "2023-04-02", ""},    // a version of disks
		{"Microsoft.ServiceBus", "locations/operationStatuses", "2024-01-01", ""}, // a namespace whose polls no specification names
		{"Microsoft.Compute", "locations/operationStatuses", "2023-04-03", driver.ReasonNoRegisteredProvider},
		{"Microsoft.Network", "virtualNetworks", "2023-09-02", driver.ReasonNoRegisteredProvider},
		{"Microsoft.Network", "virtualNetworks", "2014-01-01", driver.ReasonNoRegisteredProvider},
		{"Microsoft.Network", "virtualNetworks", "2023-09-01-preview", driver.ReasonNoRegisteredProvider},
		{"Microsoft.Network", "virtualNets", "2023-09-01", driver.ReasonInvalidResourceType},
		{"Microsoft.Frob", "widgets", "2023-09-01", driver.ReasonInvalidNamespace},
	} {
		if got := cerrors.ReasonOf(m.CheckAPIVersion(tc.namespace, tc.typ, tc.version)); got != tc.reason {
			t.Errorf("%s/%s %s: reason %q, want %q", tc.namespace, tc.typ, tc.version, got, tc.reason)
		}
	}
}

// TestNewerVersionIsLoggedOnce: once per type, however often it is used.
func TestNewerVersionIsLoggedOnce(t *testing.T) {
	var log bytes.Buffer

	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	m := New()

	for _, call := range [][2]string{
		{"virtualNetworks", "2099-01-01"}, {"VirtualNetworks", "2099-01-01"}, {"virtualNetworks", "2023-09-01"},
		{"natGateways", "2099-01-01"},
	} {
		if err := m.CheckAPIVersion("Microsoft.Network", call[0], call[1]); err != nil {
			t.Errorf("%v: %v", call, err)
		}
	}

	if n := strings.Count(log.String(), "2099-01-01"); n != 2 {
		t.Errorf("%d log lines, want one for each of 2 types:\n%s", n, log.String())
	}
}

func TestLatestAPIVersion(t *testing.T) {
	m := New()

	for typ, preview := range map[string]bool{
		"Microsoft.Storage/storageAccounts": false, "microsoft.network/VIRTUALNETWORKS": false, "Kore.AgentPlatform/organizations": true,
	} {
		got := m.LatestAPIVersion(typ)
		if got == "" || (len(got) > dateLen) != preview {
			t.Errorf("%s: %q", typ, got)
		}
	}

	for _, typ := range []string{"Microsoft.Frob/widgets", "Microsoft.Storage/widgets", "Microsoft.Storage", ""} {
		if got := m.LatestAPIVersion(typ); got != "" {
			t.Errorf("%q: %q, want none", typ, got)
		}
	}
}

func TestCheckNamespace(t *testing.T) {
	m := New()

	if err := m.CheckNamespace("microsoft.compute"); err != nil {
		t.Errorf("known namespace: %v", err)
	}

	if err := m.CheckNamespace("Contoso.Nothing"); cerrors.ReasonOf(err) != driver.ReasonInvalidNamespace {
		t.Errorf("unknown namespace = %v, want %s", err, driver.ReasonInvalidNamespace)
	}
}
