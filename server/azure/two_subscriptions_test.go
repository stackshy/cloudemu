package azure_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const (
	twinRG   = "rg1"
	twinSubA = "sub-a"
	twinSubB = "sub-b"
)

// twin is one resource that both subscriptions create under the same group and
// name. In body, {sub} is the subscription and {rg} the group id.
type twin struct{ typ, name, body string }

// twins lists the resources in the order they are created in.
func twins() []twin {
	const (
		eastus = `{"location":"eastus"}`
		global = `{"location":"global"}`
		stdPIP = `{"location":"eastus","sku":{"name":"Standard"},"properties":{"publicIPAllocationMethod":"Static"}}`
		net    = "Microsoft.Network/"
		vnet   = `{rg}/providers/Microsoft.Network/virtualNetworks/vnet`
		pip    = `{rg}/providers/Microsoft.Network/publicIPAddresses/`
	)

	subnet := func(name string) string { return `"subnet":{"id":"` + vnet + `/subnets/` + name + `"}` }
	ipConfig := func(sn, ip string) string {
		return `"ipConfigurations":[{"name":"ip","properties":{` + subnet(sn) + `,"publicIPAddress":{"id":"` + pip + ip + `"}}}]`
	}

	return []twin{
		{net + "virtualNetworks", "vnet", `{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]},` +
			`"subnets":[{"name":"vm","properties":{"addressPrefix":"10.0.0.0/24"}},` +
			`{"name":"gw","properties":{"addressPrefix":"10.0.1.0/24"}},` +
			`{"name":"AzureFirewallSubnet","properties":{"addressPrefix":"10.0.2.0/24"}},` +
			`{"name":"AzureBastionSubnet","properties":{"addressPrefix":"10.0.3.0/24"}},` +
			`{"name":"pe","properties":{"addressPrefix":"10.0.4.0/24"}}]}}`},
		{net + "networkSecurityGroups", "nsg", eastus},
		{net + "routeTables", "rt", eastus},
		{net + "publicIPAddresses", "pipgw", stdPIP},
		{net + "publicIPAddresses", "piplb", stdPIP},
		{net + "publicIPAddresses", "pipfw", stdPIP},
		{net + "publicIPAddresses", "pipbas", stdPIP},
		{net + "publicIPAddresses", "pipnat", stdPIP},
		{net + "publicIPPrefixes", "prefix", `{"location":"eastus","sku":{"name":"Standard"},"properties":{"prefixLength":30}}`},
		{net + "natGateways", "nat", `{"location":"eastus","sku":{"name":"Standard"},"properties":{"publicIpAddresses":[{"id":"` +
			pip + `pipnat"}]}}`},
		{net + "applicationSecurityGroups", "asg", eastus},
		{net + "localNetworkGateways", "lng", `{"location":"eastus","properties":{"gatewayIpAddress":"203.0.113.1",` +
			`"localNetworkAddressSpace":{"addressPrefixes":["192.168.0.0/24"]}}}`},
		{net + "ipGroups", "ipg", eastus},
		{net + "ddosProtectionPlans", "ddos", eastus},
		{net + "virtualWans", "vwan", eastus},
		{net + "serviceEndpointPolicies", "sep", eastus},
		{net + "networkWatchers", "nw", eastus},
		{net + "networkInterfaces", "nic", `{"location":"eastus","properties":{"ipConfigurations":[{"name":"ip",` +
			`"properties":{"primary":true,` + subnet("vm") + `}}]}}`},
		{"Microsoft.Compute/virtualMachines", "vm", `{"location":"eastus","properties":{"hardwareProfile":{"vmSize":"Standard_B1s"},` +
			`"osProfile":{"computerName":"vm","adminUsername":"azureuser","adminPassword":"P@ssw0rd1234!"},` +
			`"storageProfile":{"imageReference":{"publisher":"Canonical","offer":"UbuntuServer","sku":"18.04-LTS","version":"latest"}},` +
			`"networkProfile":{"networkInterfaces":[{"id":"{rg}/providers/Microsoft.Network/networkInterfaces/nic"}]}}}`},
		{net + "loadBalancers", "lb", `{"location":"eastus","sku":{"name":"Standard"},"properties":{"frontendIPConfigurations":` +
			`[{"name":"fe","properties":{"publicIPAddress":{"id":"` + pip + `piplb"}}}]}}`},
		{net + "applicationGateways", "agw", appGatewayBody(`{rg}/providers/Microsoft.Network/applicationGateways/agw`,
			vnet+"/subnets/gw", pip+"pipgw")},
		{net + "firewallPolicies", "fwp", eastus},
		{net + "azureFirewalls", "fw", `{"location":"eastus","properties":{"sku":{"name":"AZFW_VNet","tier":"Standard"},` +
			ipConfig("AzureFirewallSubnet", "pipfw") + `}}`},
		{net + "bastionHosts", "bas", `{"location":"eastus","sku":{"name":"Standard"},"properties":{` +
			ipConfig("AzureBastionSubnet", "pipbas") + `}}`},
		{net + "privateEndpoints", "pe", `{"location":"eastus","properties":{` + subnet("pe") + `,` +
			`"privateLinkServiceConnections":[{"name":"c","properties":{"privateLinkServiceId":` +
			`"{rg}/providers/Microsoft.Storage/storageAccounts/{st}","groupIds":["blob"]}}]}}`},
		{net + "privateDnsZones", "twin.internal", global},
		{"Microsoft.Cdn/profiles", "fd", `{"location":"global","sku":{"name":"Standard_AzureFrontDoor"}}`},
		{"Microsoft.DataFactory/factories", "adf", eastus},
		{"Microsoft.Databricks/workspaces", "dbx", `{"location":"eastus","sku":{"name":"standard"},"properties":{` +
			`"managedResourceGroupId":"/subscriptions/{sub}/resourceGroups/dbx-managed"}}`},
	}
}

// twinAccount is the storage account of sub; account names are global.
func twinAccount(sub string) string { return "st" + strings.ReplaceAll(sub, "-", "") }

func twinGroup(sub string) string { return "/subscriptions/" + sub + "/resourceGroups/" + twinRG }

func (w twin) path(sub string) string { return twinGroup(sub) + "/providers/" + w.typ + "/" + w.name }

// put creates or updates w in sub, tagged with who.
func (w twin) put(c *casClient, sub, who string) {
	c.t.Helper()

	body := strings.NewReplacer("{rg}", twinGroup(sub), "{sub}", sub, "{st}", twinAccount(sub)).Replace(w.body)
	body = `{"tags":{"who":"` + who + `"},` + strings.TrimPrefix(body, "{")

	c.mustPut(w.path(sub), body)
}

// check reads w back in sub and in the list of the group and of the
// subscription: each holds the resource that sub wrote and nothing of other.
func (w twin) check(c *casClient, sub, other, who string) {
	c.t.Helper()

	code, out := c.do(http.MethodGet, w.path(sub), "")
	if code != http.StatusOK {
		c.t.Errorf("GET %s: status %d: %v", w.path(sub), code, out)
		return
	}

	if id, _ := out["id"].(string); !strings.EqualFold(id, w.path(sub)) {
		c.t.Errorf("GET %s: id %q", w.path(sub), id)
	}

	if got := whoTag(out); got != who {
		c.t.Errorf("GET %s: tag who=%q, want %q", w.path(sub), got, who)
	}

	c.noForeignIDs(http.MethodGet, w.path(sub), other, out)

	for _, list := range []string{
		twinGroup(sub) + "/providers/" + w.typ,
		"/subscriptions/" + sub + "/providers/" + w.typ,
	} {
		_, body := c.do(http.MethodGet, list, "")
		c.noForeignIDs(http.MethodGet, list, other, body)

		found := 0

		for _, v := range asList(body["value"]) {
			item, _ := v.(map[string]any)
			if item["name"] == w.name {
				found++

				if id, _ := item["id"].(string); !strings.EqualFold(id, w.path(sub)) {
					c.t.Errorf("list %s: %s has id %q", list, w.name, id)
				}

				if got := whoTag(item); got != who {
					c.t.Errorf("list %s: %s has tag who=%q, want %q", list, w.name, got, who)
				}
			}
		}

		if found != 1 {
			c.t.Errorf("list %s holds %s %d times, want once", list, w.name, found)
		}
	}
}

func (c *casClient) noForeignIDs(method, path, other string, body map[string]any) {
	c.t.Helper()

	data, _ := json.Marshal(body)
	if strings.Contains(string(data), "/subscriptions/"+other+"/") {
		c.t.Errorf("%s %s names subscription %s: %s", method, path, other, data)
	}
}

func whoTag(resource map[string]any) string {
	tags, _ := resource["tags"].(map[string]any)
	who, _ := tags["who"].(string)

	return who
}

func seedTwins(c *casClient, sub, who string) {
	c.t.Helper()

	c.mustPut(twinGroup(sub), `{"location":"eastus"}`)
	c.mustPut(twinGroup(sub)+"/providers/Microsoft.Storage/storageAccounts/"+twinAccount(sub),
		`{"location":"eastus","sku":{"name":"Standard_LRS"},"kind":"StorageV2"}`)

	for _, w := range twins() {
		w.put(c, sub, who)
	}
}

// TestSameGroupAndNameInTwoSubscriptions: a resource group belongs to one
// subscription, so the same group and name in two of them are two resources.
func TestSameGroupAndNameInTwoSubscriptions(t *testing.T) {
	c := newCasClient(t)

	seedTwins(c, twinSubA, "a")
	seedTwins(c, twinSubB, "b")

	// An interface names the machine of its own subscription.
	for _, sub := range []string{twinSubA, twinSubB} {
		_, nic := c.do(http.MethodGet, twinGroup(sub)+"/providers/Microsoft.Network/networkInterfaces/nic", "")
		props, _ := nic["properties"].(map[string]any)
		vm, _ := props["virtualMachine"].(map[string]any)

		if id, _ := vm["id"].(string); !strings.HasPrefix(id, "/subscriptions/"+sub+"/") {
			t.Errorf("interface of %s names the machine %q", sub, id)
		}
	}

	for _, w := range twins() {
		w.check(c, twinSubA, twinSubB, "a")
		w.check(c, twinSubB, twinSubA, "b")
	}

	// A PUT in one subscription leaves the other one as it was.
	for _, w := range twins() {
		w.put(c, twinSubB, "b2")
		w.check(c, twinSubB, twinSubA, "b2")
		w.check(c, twinSubA, twinSubB, "a")
	}

	c.wantStatus(http.MethodDelete, twinGroup(twinSubB), http.StatusAccepted)
	c.mustPut(twinGroup(twinSubB), `{"location":"eastus"}`)

	for _, w := range twins() {
		c.wantStatus(http.MethodGet, w.path(twinSubB), http.StatusNotFound)
		w.check(c, twinSubA, twinSubB, "a")
	}

	// A DELETE of each resource in one subscription leaves the other's.
	seedTwins(c, twinSubB, "b")

	all := twins()
	for i := len(all) - 1; i >= 0; i-- {
		if code, out := c.do(http.MethodDelete, all[i].path(twinSubB), ""); code >= http.StatusMultipleChoices {
			t.Errorf("DELETE %s: status %d: %v", all[i].path(twinSubB), code, out)
		}

		c.wantStatus(http.MethodGet, all[i].path(twinSubB), http.StatusNotFound)
		all[i].check(c, twinSubA, twinSubB, "a")
	}
}

// TestGlobalNameInASecondSubscription: a SQL server, SQL managed instance,
// search service or Cosmos DB for PostgreSQL cluster name is global in Azure,
// so the second subscription is refused and does not reach the first one's.
func TestGlobalNameInASecondSubscription(t *testing.T) {
	const sqlAdmin = `"administratorLogin":"sqladmin","administratorLoginPassword":"P@ssw0rd1234!"`

	names := []twin{
		{"Microsoft.Sql/servers", "twinsql", `{"location":"eastus","properties":{` + sqlAdmin + `}}`},
		{"Microsoft.Sql/managedInstances", "twinmi", `{"location":"eastus","sku":{"name":"GP_Gen5"},"properties":{` + sqlAdmin +
			`,"subnetId":"/subscriptions/sub-a/resourceGroups/rg1/providers/Microsoft.Network/virtualNetworks/v/subnets/mi",` +
			`"vCores":4,"storageSizeInGB":32}}`},
		{"Microsoft.Search/searchServices", "twinsearch", `{"location":"eastus","sku":{"name":"basic"}}`},
		{"Microsoft.DBforPostgreSQL/serverGroupsv2", "twincpg", `{"location":"eastus","properties":{` +
			`"administratorLoginPassword":"P@ssw0rd1234!","coordinatorVCores":2,"coordinatorStorageQuotaInMb":131072,` +
			`"coordinatorServerEdition":"GeneralPurpose","nodeCount":0}}`},
	}

	c := newCasClient(t)
	c.mustPut(twinGroup(twinSubA), `{"location":"eastus"}`)
	c.mustPut(twinGroup(twinSubB), `{"location":"eastus"}`)

	for _, w := range names {
		w.put(c, twinSubA, "a")

		c.wantStatus(http.MethodGet, w.path(twinSubB), http.StatusNotFound)

		if code, out := c.do(http.MethodPut, w.path(twinSubB), w.body); code != http.StatusConflict {
			t.Errorf("PUT %s: status %d, want 409: %v", w.path(twinSubB), code, out)
		}

		c.do(http.MethodDelete, w.path(twinSubB), "")
		w.check(c, twinSubA, twinSubB, "a")
	}

	c.wantStatus(http.MethodDelete, twinGroup(twinSubB), http.StatusAccepted)

	for _, w := range names {
		w.check(c, twinSubA, twinSubB, "a")
	}
}

// TestFactoryChildrenInTwoSubscriptions gives a data factory of the same group
// and name in each subscription its own linked service and dataset, then
// deletes the factory of the second one.
func TestFactoryChildrenInTwoSubscriptions(t *testing.T) {
	c := newCasClient(t)

	factory := func(sub string) string { return twinGroup(sub) + "/providers/Microsoft.DataFactory/factories/adf" }
	children := []string{"/linkedservices/ls", "/datasets/ds"}

	for _, sub := range []string{twinSubA, twinSubB} {
		c.mustPut(twinGroup(sub), `{"location":"eastus"}`)
		c.mustPut(factory(sub), `{"location":"eastus"}`)
		c.mustPut(factory(sub)+children[0], `{"properties":{"type":"AzureBlobStorage","description":"`+sub+`","typeProperties":{}}}`)
		c.mustPut(factory(sub)+children[1], `{"properties":{"type":"Binary","description":"`+sub+
			`","linkedServiceName":{"referenceName":"ls","type":"LinkedServiceReference"}}}`)
	}

	check := func(when, sub, other string) {
		t.Helper()

		for _, child := range children {
			list, _, _ := strings.Cut(child[1:], "/")

			for _, path := range []string{factory(sub) + child, factory(sub) + "/" + list} {
				code, out := c.do(http.MethodGet, path, "")
				body, _ := json.Marshal(out)

				if code != http.StatusOK || !strings.Contains(string(body), `"description":"`+sub+`"`) ||
					strings.Contains(string(body), other) {
					t.Errorf("%s, GET %s = %d %s; want only the child of %s", when, path, code, body, sub)
				}
			}
		}
	}

	check("both", twinSubA, twinSubB)
	check("both", twinSubB, twinSubA)

	if code, out := c.do(http.MethodDelete, factory(twinSubB), ""); code != http.StatusOK {
		t.Fatalf("delete factory: %d %v", code, out)
	}

	check("after the delete", twinSubA, twinSubB)

	c.mustPut(factory(twinSubB), `{"location":"eastus"}`)

	for _, child := range children {
		if code, _ := c.do(http.MethodGet, factory(twinSubB)+child, ""); code != http.StatusNotFound {
			t.Errorf("GET %s of the new factory = %d, want 404", child, code)
		}
	}
}
