package azure_test

import (
	"net/http"
	"strings"
	"testing"
)

// seedOtherTypes creates one resource of each type that the family seeds leave
// out, in a group that seedNetworkFamilies filled, and returns their paths.
func seedOtherTypes(c *casClient, rg string) []string {
	c.t.Helper()

	const loc = `{"location":"eastus"}`

	subnet := func(name, prefix string) string {
		id := resPath(rg, "Microsoft.Network/virtualNetworks", "vnet") + "/subnets/" + name
		c.mustPut(id, `{"properties":{"addressPrefix":"`+prefix+`"}}`)

		return id
	}
	ipConfig := func(name, prefix string) string {
		pip := resPath(rg, "Microsoft.Network/publicIPAddresses", "pip-"+strings.ToLower(name))
		c.mustPut(pip, `{"location":"eastus","sku":{"name":"Standard"},"properties":{"publicIPAllocationMethod":"Static"}}`)

		return `"ipConfigurations":[{"name":"ip","properties":{"subnet":{"id":"` + subnet(name, prefix) +
			`"},"publicIPAddress":{"id":"` + pip + `"}}}]`
	}

	env := resPath(rg, "Microsoft.App/managedEnvironments", "env1")
	storage := resPath(rg, "Microsoft.Storage/storageAccounts", "st"+strings.ToLower(rg))
	container := `"template":{"containers":[{"name":"c1","image":"nginx"}]}`

	var paths []string

	for _, r := range []struct{ typ, name, body string }{
		{"Microsoft.Compute/virtualMachineScaleSets", "ss1", `{"location":"eastus","sku":{"name":"Standard_B1s","capacity":1},"properties":{}}`},
		{"Microsoft.Network/networkSecurityGroups", "nsg1", loc},
		{
			"Microsoft.Network/azureFirewalls", "fw1", `{"location":"eastus","properties":{"sku":{"name":"AZFW_VNet","tier":"Standard"},` +
				ipConfig("AzureFirewallSubnet", "10.0.2.0/24") + `}}`,
		},
		{
			"Microsoft.Network/bastionHosts", "bas1", `{"location":"eastus","sku":{"name":"Standard"},"properties":{` +
				ipConfig("AzureBastionSubnet", "10.0.3.0/24") + `}}`,
		},
		{"Microsoft.Network/privateDnsZones", "cas.internal", `{"location":"global"}`},
		{"Microsoft.Cdn/profiles", "fd1", `{"location":"global","sku":{"name":"Standard_AzureFrontDoor"}}`},
		{"Microsoft.App/managedEnvironments", "env1", `{"location":"eastus","properties":{}}`},
		{
			"Microsoft.App/containerApps", "app1", `{"location":"eastus","properties":{"managedEnvironmentId":"` + env + `",` +
				container + `}}`,
		},
		{
			"Microsoft.App/jobs", "job1", `{"location":"eastus","properties":{"environmentId":"` + env + `","configuration":{` +
				`"triggerType":"Manual","replicaTimeout":60,"manualTriggerConfig":{"parallelism":1,"replicaCompletionCount":1}},` +
				container + `}}`,
		},
		{
			"Microsoft.Synapse/workspaces", "syn" + strings.ToLower(rg), `{"location":"eastus","identity":{"type":"SystemAssigned"},` +
				`"properties":{"defaultDataLakeStorage":{"accountUrl":"https://st` + strings.ToLower(rg) + `.dfs.core.windows.net",` +
				`"filesystem":"fs","resourceId":"` + storage + `"},"sqlAdministratorLogin":"sqladmin",` +
				`"sqlAdministratorLoginPassword":"P@ssw0rd1234!"}}`,
		},
		{"Microsoft.Insights/components", "ai1", `{"location":"eastus","kind":"web","properties":{"Application_Type":"web"}}`},
		{"Microsoft.DataFactory/factories", "adf" + strings.ToLower(rg), loc},
		{
			"Microsoft.ApiManagement/service", "apim" + strings.ToLower(rg), `{"location":"eastus","sku":{"name":"Developer","capacity":1},` +
				`"properties":{"publisherEmail":"a@example.com","publisherName":"a"}}`,
		},
		{"Microsoft.Logic/workflows", "wf1", `{"location":"eastus","properties":{"definition":{"$schema":"https://schema.management.azure.com/` +
			`providers/Microsoft.Logic/schemas/2016-06-01/workflowdefinition.json#","contentVersion":"1.0.0.0","triggers":{},"actions":{}}}}`},
	} {
		path := resPath(rg, r.typ, r.name)
		c.mustPut(path, r.body)
		paths = append(paths, path)
	}

	return paths
}

// TestResourceGroupDeleteCascadesEveryType creates a resource of every type a
// group delete has to remove, deletes the group and reads each one back after
// the group exists again. A handler that takes over one of these types and
// keeps it where no member of the group delete finds it fails here.
func TestResourceGroupDeleteCascadesEveryType(t *testing.T) {
	const rg = "Every1"

	c := newCasClient(t)

	tail, _ := seedTailFamilies(c, rg, "33333333-3333-3333-3333-333333333333")

	var paths []string
	for _, seeded := range [][]string{
		tail, seedAzureRMFamilies(c, rg), seedDataFamilies(c, rg), seedNetworkFamilies(c, rg), seedOtherTypes(c, rg),
		{
			resPath(rg, "Microsoft.Network/networkInterfaces", "nic-vm1"),
			resPath(rg, "Microsoft.Storage/storageAccounts", "st"+strings.ToLower(rg)),
		},
	} {
		paths = append(paths, seeded...)
	}

	for _, typ := range []string{
		"Microsoft.Compute/virtualMachines", "Microsoft.Compute/virtualMachineScaleSets",
		"Microsoft.Compute/disks", "Microsoft.Compute/snapshots", "Microsoft.Compute/images",
		"Microsoft.Compute/sshPublicKeys", "Microsoft.Network/dnsZones",
		"Microsoft.ContainerRegistry/registries", "Microsoft.ContainerService/managedClusters",
		"Microsoft.ContainerInstance/containerGroups", "Microsoft.Network/virtualNetworks",
		"Microsoft.Network/publicIPAddresses", "Microsoft.Network/networkInterfaces",
		"Microsoft.Network/networkSecurityGroups", "Microsoft.Network/loadBalancers",
		"Microsoft.Network/applicationGateways", "Microsoft.Network/azureFirewalls",
		"Microsoft.Network/bastionHosts", "Microsoft.Network/privateDnsZones", "Microsoft.Cdn/profiles",
		"Microsoft.Storage/storageAccounts", "Microsoft.ManagedIdentity/userAssignedIdentities",
		"Microsoft.KeyVault/vaults", "Microsoft.DocumentDB/databaseAccounts",
		"Microsoft.ServiceBus/namespaces", "Microsoft.EventHub/namespaces", "Microsoft.Sql/servers",
		"Microsoft.Cache/redis", "Microsoft.OperationalInsights/workspaces",
		"Microsoft.DBforMySQL/flexibleServers", "Microsoft.DBforPostgreSQL/flexibleServers",
		"Microsoft.Search/searchServices", "Microsoft.Web/sites", "Microsoft.Web/serverfarms",
		"Microsoft.Insights/actionGroups", "Microsoft.EventGrid/topics",
		"Microsoft.NotificationHubs/namespaces", "Microsoft.Databricks/workspaces",
		"Microsoft.Kusto/clusters", "Microsoft.CognitiveServices/accounts",
		"Microsoft.App/containerApps", "Microsoft.App/jobs", "Microsoft.Synapse/workspaces", "Microsoft.Insights/components",
		"Microsoft.DataFactory/factories", "Microsoft.ApiManagement/service", "Microsoft.Logic/workflows",
	} {
		if !strings.Contains(strings.Join(paths, "\n"), "/providers/"+typ+"/") {
			t.Errorf("no %s was created", typ)
		}
	}

	for _, p := range paths {
		c.wantStatus(http.MethodGet, p, http.StatusOK)
	}

	c.wantStatus(http.MethodDelete, rgPath(rg), http.StatusAccepted)
	c.mustPut(rgPath(rg), `{"location":"eastus"}`)

	for _, p := range paths {
		c.wantStatus(http.MethodGet, p, http.StatusNotFound)
	}
}
