package azure_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
)

func twinNet(sub, typ, name string) string {
	return twinGroup(sub) + "/providers/Microsoft.Network/" + typ + "/" + name
}

func twinVNet(c *casClient, sub, name, prefix string) {
	c.t.Helper()

	c.mustPut(twinNet(sub, "virtualNetworks", name), `{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["`+prefix+
		`.0.0/16"]},"subnets":[{"name":"s","properties":{"addressPrefix":"`+prefix+`.0.0/24"}}]}}`)
}

// TestPeeringAcrossSubscriptions: a hub in one subscription and a spoke in
// another connect, also when both networks have the same group and name.
func TestPeeringAcrossSubscriptions(t *testing.T) {
	for _, spoke := range []string{"spoke", "hub"} {
		t.Run(spoke, func(t *testing.T) {
			c := newCasClient(t)

			c.mustPut(twinGroup(twinSubA), `{"location":"eastus"}`)
			c.mustPut(twinGroup(twinSubB), `{"location":"eastus"}`)
			twinVNet(c, twinSubA, "hub", "10.0")
			twinVNet(c, twinSubB, spoke, "10.1")

			hub, other := twinNet(twinSubA, "virtualNetworks", "hub"), twinNet(twinSubB, "virtualNetworks", spoke)
			there, back := hub+"/virtualNetworkPeerings/there", other+"/virtualNetworkPeerings/back"

			state := func(path string) string {
				_, out := c.do(http.MethodGet, path, "")
				props, _ := out["properties"].(map[string]any)
				got, _ := props["peeringState"].(string)

				return got
			}

			c.mustPut(there, `{"properties":{"remoteVirtualNetwork":{"id":"`+other+`"}}}`)

			if got := state(there); got != "Initiated" {
				t.Errorf("first side alone = %q, want Initiated", got)
			}

			c.mustPut(back, `{"properties":{"remoteVirtualNetwork":{"id":"`+hub+`"}}}`)

			if a, b := state(there), state(back); a != "Connected" || b != "Connected" {
				t.Errorf("both sides = %q and %q, want Connected", a, b)
			}

			c.do(http.MethodDelete, back, "")

			if got := state(there); got != "Disconnected" {
				t.Errorf("after the other side is deleted = %q, want Disconnected", got)
			}
		})
	}
}

// TestPeeringNamesAnUnknownSubscription: a remote id with a subscription that
// does not exist means the network of the default one, on both sides.
func TestPeeringNamesAnUnknownSubscription(t *testing.T) {
	c := newCasClient(t)
	sub := config.NewOptions().AccountID

	c.mustPut(twinGroup(sub), `{"location":"eastus"}`)
	twinVNet(c, sub, "hub", "10.0")
	twinVNet(c, sub, "spoke", "10.1")

	hub, spoke := twinNet(sub, "virtualNetworks", "hub"), twinNet(sub, "virtualNetworks", "spoke")
	unknown := strings.Replace(hub, sub, "99999999-9999-9999-9999-999999999999", 1)

	c.mustPut(hub+"/virtualNetworkPeerings/there", `{"properties":{"remoteVirtualNetwork":{"id":"`+spoke+`"}}}`)
	c.mustPut(spoke+"/virtualNetworkPeerings/back", `{"properties":{"remoteVirtualNetwork":{"id":"`+unknown+`"}}}`)

	for _, path := range []string{hub + "/virtualNetworkPeerings/there", spoke + "/virtualNetworkPeerings/back"} {
		_, out := c.do(http.MethodGet, path, "")
		if data, _ := json.Marshal(out); !strings.Contains(string(data), `"peeringState":"Connected"`) {
			t.Errorf("GET %s = %s, want Connected", path, data)
		}
	}
}

// TestLoadBalancerInventoryOfTwoSubscriptions: the resource list of a
// subscription holds its own load balancer, until that one is deleted.
func TestLoadBalancerInventoryOfTwoSubscriptions(t *testing.T) {
	c := newCasClient(t)

	listed := func(sub string) int {
		code, out := c.do(http.MethodGet, "/subscriptions/"+sub+"/resources", "")
		if _, ok := out["value"].([]any); code != http.StatusOK || !ok {
			t.Fatalf("resources of %s = %d %v, want 200 with a list", sub, code, out)
		}

		n := 0

		for _, v := range asList(out["value"]) {
			item, _ := v.(map[string]any)
			if typ, _ := item["type"].(string); strings.EqualFold(typ, "Microsoft.Network/loadBalancers") {
				n++
			}
		}

		return n
	}
	want := func(when string, a, b int) {
		t.Helper()

		if gotA, gotB := listed(twinSubA), listed(twinSubB); gotA != a || gotB != b {
			t.Errorf("%s: load balancers listed = %d and %d, want %d and %d", when, gotA, gotB, a, b)
		}
	}

	for _, sub := range []string{twinSubA, twinSubB} {
		c.mustPut(twinGroup(sub), `{"location":"eastus"}`)
		c.mustPut(twinNet(sub, "loadBalancers", "lb"), `{"location":"eastus"}`)
	}

	want("one in each", 1, 1)
	c.do(http.MethodDelete, twinNet(twinSubB, "loadBalancers", "lb"), "")
	want("after the delete in b", 1, 0)

	c.mustPut(twinNet(twinSubB, "loadBalancers", "only-b"), `{"location":"eastus"}`)
	want("another one in b", 1, 1)
	c.wantStatus(http.MethodDelete, twinGroup(twinSubB), http.StatusAccepted)
	c.mustPut(twinGroup(twinSubB), `{"location":"eastus"}`)
	want("after the group delete in b", 1, 0)
}

// TestReferencesStayInTheSubscription: a VM takes no network interface and a
// NAT gateway no public IP of another subscription, and neither takes its own
// one of the same name instead.
func TestReferencesStayInTheSubscription(t *testing.T) {
	c := newCasClient(t)

	for _, sub := range []string{twinSubA, twinSubB} {
		c.mustPut(twinGroup(sub), `{"location":"eastus"}`)
		twinVNet(c, sub, "vnet", "10.0")
		c.mustPut(twinNet(sub, "networkInterfaces", "nic"), `{"location":"eastus","properties":{"ipConfigurations":[{"name":"ip",`+
			`"properties":{"subnet":{"id":"`+twinNet(sub, "virtualNetworks", "vnet")+`/subnets/s"}}}]}}`)
		c.mustPut(twinNet(sub, "publicIPAddresses", "pip"),
			`{"location":"eastus","sku":{"name":"Standard"},"properties":{"publicIPAllocationMethod":"Static"}}`)
	}

	vm := func(sub string) string {
		return `{"location":"eastus","properties":{"hardwareProfile":{"vmSize":"Standard_B1s"},"osProfile":{"computerName":"vm",` +
			`"adminUsername":"azureuser","adminPassword":"P@ssw0rd1234!"},"storageProfile":{"imageReference":{"publisher":"Canonical",` +
			`"offer":"UbuntuServer","sku":"18.04-LTS","version":"latest"}},"networkProfile":{"networkInterfaces":[{"id":"` +
			twinNet(sub, "networkInterfaces", "nic") + `"}]}}}`
	}
	nat := func(sub string) string {
		return `{"location":"eastus","sku":{"name":"Standard"},"properties":{"publicIpAddresses":[{"id":"` +
			twinNet(sub, "publicIPAddresses", "pip") + `"}]}}`
	}
	vmPath := twinGroup(twinSubB) + "/providers/Microsoft.Compute/virtualMachines/vm"
	natPath := twinNet(twinSubB, "natGateways", "nat")

	for path, body := range map[string]string{vmPath: vm(twinSubA), natPath: nat(twinSubA)} {
		if code, out := c.do(http.MethodPut, path, body); code != http.StatusBadRequest {
			t.Errorf("PUT %s with a resource of %s = %d %v, want 400", path, twinSubA, code, out)
		}
	}

	_, nic := c.do(http.MethodGet, twinNet(twinSubB, "networkInterfaces", "nic"), "")
	if data, _ := json.Marshal(nic); strings.Contains(string(data), `"virtualMachine"`) {
		t.Errorf("the refused VM holds the interface: %s", data)
	}

	c.mustPut(vmPath, vm(twinSubB))
	c.mustPut(natPath, nat(twinSubB))
}

// TestLoadBalancerHeldFromAnotherSubscription: an interface of one subscription
// in a backend pool of another one's load balancer is a member of the pool, and
// keeps the load balancer from being deleted.
func TestLoadBalancerHeldFromAnotherSubscription(t *testing.T) {
	c := newCasClient(t)

	for _, sub := range []string{twinSubA, twinSubB} {
		c.mustPut(twinGroup(sub), `{"location":"eastus"}`)
	}

	twinVNet(c, twinSubB, "vnet", "10.0")

	lb := twinNet(twinSubA, "loadBalancers", "lb")
	c.mustPut(lb, `{"location":"eastus","properties":{"backendAddressPools":[{"name":"pool"}]}}`)
	c.mustPut(twinNet(twinSubB, "networkInterfaces", "member"), `{"location":"eastus","properties":{"ipConfigurations":[{"name":"ip",`+
		`"properties":{"subnet":{"id":"`+twinNet(twinSubB, "virtualNetworks", "vnet")+`/subnets/s"},`+
		`"loadBalancerBackendAddressPools":[{"id":"`+lb+`/backendAddressPools/pool"}]}}]}}`)

	_, out := c.do(http.MethodGet, lb, "")
	if data, _ := json.Marshal(out); !strings.Contains(string(data), twinNet(twinSubB, "networkInterfaces", "member")+"/") {
		t.Errorf("the pool does not list its member under the id of subscription b: %s", data)
	}

	if code, out := c.do(http.MethodDelete, lb, ""); code != http.StatusBadRequest || errorCode(out) != "InUseLoadBalancerCannotBeDeleted" {
		t.Errorf("DELETE of a load balancer in use = %d %v, want 400 InUseLoadBalancerCannotBeDeleted", code, out)
	}

	c.wantStatus(http.MethodGet, lb, http.StatusOK)
}

// TestSearchChildrenOfAnotherSubscription: a search service name is global, so
// the connections and links of a service are reached in its subscription only.
func TestSearchChildrenOfAnotherSubscription(t *testing.T) {
	c := newCasClient(t)

	service := func(sub string) string { return twinGroup(sub) + "/providers/Microsoft.Search/searchServices/srch-one" }
	children := []string{"/privateEndpointConnections/conn", "/sharedPrivateLinkResources/link"}

	for _, sub := range []string{twinSubA, twinSubB} {
		c.mustPut(twinGroup(sub), `{"location":"eastus"}`)
	}

	c.mustPut(service(twinSubB), `{"location":"eastus","sku":{"name":"basic"}}`)
	c.mustPut(service(twinSubB)+children[0], `{"properties":{"privateLinkServiceConnectionState":{"status":"Approved"}}}`)
	c.mustPut(service(twinSubB)+children[1], `{"properties":{"groupId":"blob","privateLinkResourceId":"`+twinGroup(twinSubB)+
		`/providers/Microsoft.Storage/storageAccounts/st"}}`)

	for _, child := range children {
		list, _, _ := strings.Cut(child[1:], "/")
		_, before := c.do(http.MethodGet, service(twinSubB)+child, "")

		for _, call := range [][2]string{{http.MethodGet, child}, {http.MethodGet, "/" + list}, {http.MethodDelete, child}} {
			if code, out := c.do(call[0], service(twinSubA)+call[1], ""); code != http.StatusNotFound || errorCode(out) == "" {
				t.Errorf("%s %s in %s = %d %v, want 404 with an error code", call[0], call[1], twinSubA, code, out)
			}
		}

		code, after := c.do(http.MethodGet, service(twinSubB)+child, "")
		if id, _ := after["id"].(string); code != http.StatusOK || !strings.EqualFold(id, service(twinSubB)+child) ||
			!reflect.DeepEqual(before, after) {
			t.Errorf("GET %s = %d %v, want %v", child, code, after, before)
		}
	}
}
