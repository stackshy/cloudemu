package azure

import (
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

var updateAsyncHeaders = flag.Bool("update-async-headers", false, "rewrite testdata/async_headers.golden")

const asyncHeadersGolden = "testdata/async_headers.golden"

// asyncCall is one ARM write. A path is below the resource group's providers
// unless it starts with "/".
type asyncCall struct {
	method, path, body string
}

const (
	goldenRG  = goldenSub + "/resourceGroups/rg"
	goldenRP  = goldenRG + "/providers/"
	goldenLoc = `"location":"westus2"`
)

func computeAsyncCalls() []asyncCall {
	const (
		compute = "Microsoft.Compute/"
		vm      = compute + "virtualMachines/vm"
		vmss    = compute + "virtualMachineScaleSets/ss"
		disk    = `{"location":"westus2","properties":{"creationData":{"createOption":"Empty"},"diskSizeGB":8}}`
		vmBody  = `{"location":"westus2","properties":{"hardwareProfile":{"vmSize":"Standard_B1s"},` +
			`"storageProfile":{"imageReference":{"publisher":"Canonical","offer":"0001-com-ubuntu-server-jammy","sku":"22_04-lts",` +
			`"version":"latest"}},` +
			`"networkProfile":{"networkInterfaces":[{"id":"` + goldenRP + `Microsoft.Network/networkInterfaces/vmnic"}]},` +
			`"osProfile":{"computerName":"vm","adminUsername":"u","adminPassword":"Passw0rd!x"}}}`
		ssBody = `{"location":"westus2","sku":{"name":"Standard_B1s","capacity":1},"properties":{"virtualMachineProfile":{}}}`
		source = `{"location":"westus2","properties":{"creationData":{"createOption":"Copy",` +
			`"sourceResourceId":"` + goldenRP + compute + `disks/d"}}}`
		image = `{"location":"westus2","properties":{"storageProfile":{"osDisk":{"osType":"Linux","osState":"Generalized",` +
			`"managedDisk":{"id":"` + goldenRP + compute + `disks/d"}}}}}`
		definition = `{"location":"westus2","properties":{"osType":"Linux","osState":"Generalized",` +
			`"identifier":{"publisher":"p","offer":"o","sku":"s"}}}`
		version = `{"location":"westus2","properties":{"storageProfile":{"source":{"id":"` + goldenRP + compute + `images/i"}}}}`
	)

	calls := []asyncCall{
		{http.MethodPut, "Microsoft.Network/virtualNetworks/vmnet", `{"location":"westus2","properties":{` +
			`"addressSpace":{"addressPrefixes":["10.8.0.0/16"]},"subnets":[{"name":"s","properties":{"addressPrefix":"10.8.1.0/24"}}]}}`},
		{http.MethodPut, "Microsoft.Network/networkInterfaces/vmnic", `{"location":"westus2","properties":{` +
			`"ipConfigurations":[{"name":"ip","properties":{"primary":true,"subnet":{"id":"` + goldenRP +
			`Microsoft.Network/virtualNetworks/vmnet/subnets/s"}}}]}}`},
		{http.MethodPut, compute + "disks/d", disk},
		{http.MethodPut, compute + "disks/d", disk},
		{http.MethodPost, compute + "disks/d/beginGetAccess", `{"access":"Read","durationInSeconds":60}`},
		{http.MethodPost, compute + "disks/d/endGetAccess", ""},
		{http.MethodPut, compute + "snapshots/s", source},
		{http.MethodPut, compute + "snapshots/s", source},
		{http.MethodPatch, compute + "snapshots/s", `{"tags":{"a":"b"}}`},
		{http.MethodPut, compute + "images/i", image},
		{http.MethodPut, vm, vmBody},
		{http.MethodPut, vm, vmBody},
		{http.MethodPatch, vm, `{"tags":{"a":"b"}}`},
	}

	for _, action := range []string{
		"powerOff", "start", "restart", "reapply", "redeploy", "assessPatches", "deallocate", "start", "simulateEviction", "generalize",
	} {
		calls = append(calls, asyncCall{http.MethodPost, vm + "/" + action, ""})
	}

	return append(calls,
		asyncCall{http.MethodPost, vm + "/runCommand", `{"commandId":"RunShellScript","script":["true"]}`},
		asyncCall{http.MethodDelete, vm, ""},
		asyncCall{http.MethodPut, vmss, ssBody},
		asyncCall{http.MethodPut, vmss, ssBody},
		asyncCall{http.MethodPost, vmss + "/powerOff", ""},
		asyncCall{http.MethodPost, vmss + "/start", ""},
		asyncCall{http.MethodPost, vmss + "/restart", ""},
		asyncCall{http.MethodPost, vmss + "/deallocate", ""},
		asyncCall{http.MethodPost, vmss + "/virtualMachines/0/start", ""},
		asyncCall{http.MethodDelete, vmss + "/virtualMachines/0", ""},
		asyncCall{http.MethodDelete, vmss, ""},
		asyncCall{http.MethodPut, compute + "galleries/g", `{` + goldenLoc + `}`},
		asyncCall{http.MethodPut, compute + "galleries/g", `{` + goldenLoc + `}`},
		asyncCall{http.MethodPut, compute + "galleries/g/images/def", definition},
		asyncCall{http.MethodPut, compute + "galleries/g/images/def/versions/1.0.0", version},
		asyncCall{http.MethodDelete, compute + "galleries/g/images/def/versions/1.0.0", ""},
		asyncCall{http.MethodDelete, compute + "galleries/g/images/def", ""},
		asyncCall{http.MethodDelete, compute + "galleries/g", ""},
		asyncCall{http.MethodPut, compute + "hostGroups/hg", `{"location":"westus2","properties":{"platformFaultDomainCount":1}}`},
		asyncCall{
			http.MethodPut, compute + "hostGroups/hg/hosts/h",
			`{"location":"westus2","sku":{"name":"DSv3-Type1"},"properties":{"platformFaultDomain":0}}`,
		},
		asyncCall{http.MethodPost, compute + "hostGroups/hg/hosts/h/restart", ""},
		asyncCall{http.MethodPost, compute + "hostGroups/hg/hosts/h/redeploy", ""},
		asyncCall{http.MethodDelete, compute + "hostGroups/hg/hosts/h", ""},
		asyncCall{http.MethodPut, compute + "capacityReservationGroups/cg", `{` + goldenLoc + `}`},
		asyncCall{
			http.MethodPut, compute + "capacityReservationGroups/cg/capacityReservations/cr",
			`{"location":"westus2","sku":{"name":"Standard_D2s_v3","capacity":1}}`,
		},
		asyncCall{http.MethodDelete, compute + "capacityReservationGroups/cg/capacityReservations/cr", ""},
		asyncCall{http.MethodDelete, compute + "images/i", ""},
		asyncCall{http.MethodDelete, compute + "snapshots/s", ""},
		asyncCall{http.MethodDelete, compute + "disks/d", ""},
		asyncCall{http.MethodDelete, compute + "disks/d", ""},
	)
}

func networkAsyncCalls() []asyncCall {
	const (
		network = "Microsoft.Network/"
		vnet    = network + "virtualNetworks/v"
		subnet  = goldenRP + vnet + "/subnets/s"
		body    = `{"location":"westus2","properties":{}}`
		gateway = `{"location":"westus2","properties":{"gatewayType":"Vpn","vpnType":"RouteBased","sku":{"name":"VpnGw1","tier":"VpnGw1"},` +
			`"ipConfigurations":[{"name":"c","properties":{"subnet":{"id":"` + goldenRP + vnet + `/subnets/GatewaySubnet"},` +
			`"publicIPAddress":{"id":"` + goldenRP + network + `publicIPAddresses/ip"}}}]}}`
		connection = `{"location":"westus2","properties":{"connectionType":"IPsec","sharedKey":"k",` +
			`"virtualNetworkGateway1":{"id":"` + goldenRP + network + `virtualNetworkGateways/gw"},` +
			`"localNetworkGateway2":{"id":"` + goldenRP + network + `localNetworkGateways/lg"}}}`
		ipConfig = `{"location":"westus2","properties":{"ipConfigurations":[{"name":"c","properties":{"subnet":{"id":"` + subnet + `"}}}]}}`
		link     = `{"location":"westus2","properties":{"ipConfigurations":[{"name":"c","properties":{"subnet":{"id":"` + subnet + `"}}}],` +
			`"loadBalancerFrontendIpConfigurations":[{"id":"` + goldenRP + network + `loadBalancers/lb/frontendIPConfigurations/fe"}]}}`
		endpoint = `{"location":"westus2","properties":{"subnet":{"id":"` + subnet + `"},"privateLinkServiceConnections":[{"name":"c",` +
			`"properties":{"privateLinkServiceId":"` + goldenRP + `Microsoft.Storage/storageAccounts/a","groupIds":["blob"]}}]}}`
		rule = `{"properties":{"protocol":"Tcp","access":"Allow","direction":"Inbound","priority":100,"sourceAddressPrefix":"*",` +
			`"destinationAddressPrefix":"*","sourcePortRange":"*","destinationPortRange":"80"}}`
		lb = `{"location":"westus2","sku":{"name":"Standard"},"properties":{"frontendIPConfigurations":[{"name":"fe","properties":{}}]}}`
	)

	put := func(path, body string) asyncCall { return asyncCall{http.MethodPut, network + path, body} }
	del := func(path string) asyncCall { return asyncCall{http.MethodDelete, network + path, ""} }
	tag := func(path string) asyncCall { return asyncCall{http.MethodPatch, network + path, `{"tags":{"a":"b"}}`} }

	return []asyncCall{
		put("virtualNetworks/v", `{"location":"West US 2","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]}}}`),
		put("virtualNetworks/v", `{"location":"westus2","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]}}}`),
		tag("virtualNetworks/v"),
		put("virtualNetworks/inline", `{"location":"westus2","properties":{"addressSpace":{"addressPrefixes":["10.9.0.0/16"]},`+
			`"subnets":[{"name":"a","properties":{"addressPrefix":"10.9.1.0/24"}}]}}`),
		put("virtualNetworks/v/subnets/s", `{"properties":{"addressPrefix":"10.0.1.0/24"}}`),
		put("virtualNetworks/v/subnets/s", `{"properties":{"addressPrefix":"10.0.1.0/24"}}`),
		put("virtualNetworks/v/subnets/GatewaySubnet", `{"properties":{"addressPrefix":"10.0.2.0/24"}}`),
		put("virtualNetworks/v/virtualNetworkPeerings/p",
			`{"properties":{"remoteVirtualNetwork":{"id":"`+goldenRP+network+`virtualNetworks/inline"}}}`),
		del("virtualNetworks/v/virtualNetworkPeerings/p"),
		put("networkSecurityGroups/nsg", body),
		put("networkSecurityGroups/nsg", body),
		tag("networkSecurityGroups/nsg"),
		put("networkSecurityGroups/nsg/securityRules/r", rule),
		put("networkSecurityGroups/nsg/securityRules/r", rule),
		del("networkSecurityGroups/nsg/securityRules/r"),
		put("routeTables/rt", body),
		put("routeTables/rt", body),
		put("routeTables/rt/routes/r", `{"properties":{"addressPrefix":"0.0.0.0/0","nextHopType":"Internet"}}`),
		put("routeTables/rt/routes/r", `{"properties":{"addressPrefix":"0.0.0.0/0","nextHopType":"Internet"}}`),
		del("routeTables/rt/routes/r"),
		put("publicIPAddresses/ip", `{"location":"westus2","sku":{"name":"Standard"},"properties":{"publicIPAllocationMethod":"Static"}}`),
		put("publicIPAddresses/ip", `{"location":"westus2","sku":{"name":"Standard"},"properties":{"publicIPAllocationMethod":"Static"}}`),
		tag("publicIPAddresses/ip"),
		put("publicIPPrefixes/pre", `{"location":"westus2","sku":{"name":"Standard"},"properties":{"prefixLength":28}}`),
		put("natGateways/nat", `{"location":"westus2","sku":{"name":"Standard"},"properties":{}}`),
		put("natGateways/nat", `{"location":"westus2","sku":{"name":"Standard"},"properties":{}}`),
		put("networkInterfaces/nic", ipConfig),
		put("networkInterfaces/nic", ipConfig),
		tag("networkInterfaces/nic"),
		put("virtualNetworkGateways/gw", gateway),
		tag("virtualNetworkGateways/gw"),
		put("localNetworkGateways/lg", `{"location":"westus2","properties":{"gatewayIpAddress":"1.2.3.4"}}`),
		tag("localNetworkGateways/lg"),
		put("connections/co", connection),
		tag("connections/co"),
		put("applicationSecurityGroups/asg", body),
		put("loadBalancers/lb", lb),
		put("loadBalancers/lb", lb),
		put("loadBalancers/lb/backendAddressPools/be", `{"properties":{}}`),
		put("loadBalancers/lb/inboundNatRules/n", `{"properties":{"frontendPort":80,"backendPort":80,"protocol":"Tcp",`+
			`"frontendIPConfiguration":{"id":"`+goldenRP+network+`loadBalancers/lb/frontendIPConfigurations/fe"}}}`),
		put("privateLinkServices/pls", link),
		put("privateEndpoints/pe", endpoint),
		put("privateEndpoints/pe/privateDnsZoneGroups/z", `{"properties":{"privateDnsZoneConfigs":[]}}`),
		del("privateEndpoints/pe/privateDnsZoneGroups/z"),
		put("networkWatchers/nw", body),
		put("ddosProtectionPlans/dd", body),
		del("ddosProtectionPlans/dd"),
		del("privateEndpoints/pe"),
		del("privateLinkServices/pls"),
		del("loadBalancers/lb/inboundNatRules/n"),
		del("loadBalancers/lb/backendAddressPools/be"),
		del("loadBalancers/lb"),
		del("applicationSecurityGroups/asg"),
		del("connections/co"),
		del("localNetworkGateways/lg"),
		del("virtualNetworkGateways/gw"),
		del("networkInterfaces/nic"),
		del("natGateways/nat"),
		del("publicIPPrefixes/pre"),
		del("publicIPAddresses/ip"),
		del("routeTables/rt"),
		del("networkSecurityGroups/nsg"),
		del("virtualNetworks/v/subnets/s"),
		del("virtualNetworks/v"),
		del("virtualNetworks/v"),
	}
}

func platformAsyncCalls() []asyncCall {
	const (
		aks       = "Microsoft.ContainerService/managedClusters/aks"
		app       = "Microsoft.App/"
		cassandra = "Microsoft.DocumentDB/cassandraClusters/cas"
		citus     = "Microsoft.DBforPostgreSQL/serverGroupsv2/citus"
		flex      = "Microsoft.DBforPostgreSQL/flexibleServers/pgs"
		vault     = "Microsoft.KeyVault/vaults/golden-kv"
		appEnv    = goldenRP + app + "managedEnvironments/env"
		flexBody  = `{"location":"westus2","sku":{"name":"Standard_B1ms","tier":"Burstable"},` +
			`"properties":{"administratorLogin":"u","administratorLoginPassword":"Passw0rd!x","version":"16","storage":{"storageSizeGB":32}}}`
	)

	return []asyncCall{
		{http.MethodPut, aks, `{"location":"westus2","properties":{"dnsPrefix":"a",` +
			`"agentPoolProfiles":[{"name":"p","count":1,"mode":"System"}]}}`},
		{http.MethodPost, aks + "/stop", ""},
		{http.MethodPost, aks + "/start", ""},
		{http.MethodDelete, aks, ""},
		{http.MethodPut, app + "managedEnvironments/env", `{"location":"West US 2","properties":{}}`},
		{http.MethodPut, app + "managedEnvironments/env", `{"location":"West US 2","properties":{}}`},
		{
			http.MethodPut, app + "containerApps/app",
			`{"location":"westus2","properties":{"managedEnvironmentId":"` + appEnv + `","template":{"containers":[{"name":"c","image":"i"}]}}}`,
		},
		{
			http.MethodPut, app + "jobs/job", `{"location":"westus2","properties":{"environmentId":"` + appEnv + `",` +
				`"configuration":{"triggerType":"Manual","replicaTimeout":60,"manualTriggerConfig":{"parallelism":1,"replicaCompletionCount":1}},` +
				`"template":{"containers":[{"name":"c","image":"i"}]}}}`,
		},
		{http.MethodDelete, app + "containerApps/app", ""},
		{
			http.MethodPut, cassandra, `{"location":"westus2","properties":{"delegatedManagementSubnetId":"` + goldenRP +
				`Microsoft.Network/virtualNetworks/v/subnets/s","initialCassandraAdminPassword":"x","cassandraVersion":"4.0"}}`,
		},
		{http.MethodPost, cassandra + "/deallocate", ""},
		{http.MethodPost, cassandra + "/start", ""},
		{http.MethodPost, cassandra + "/invokeCommand", `{"command":"nodetool status","host":"10.0.0.1"}`},
		{http.MethodDelete, cassandra, ""},
		{
			http.MethodPut, citus, `{"location":"westus2","properties":{"administratorLoginPassword":"Passw0rd!x","postgresqlVersion":"15",` +
				`"citusVersion":"12.1","coordinatorServerEdition":"GeneralPurpose","coordinatorVCores":2,` +
				`"coordinatorStorageQuotaInMb":131072,"nodeCount":0}}`,
		},
		{http.MethodPost, citus + "/restart", ""},
		{http.MethodPost, citus + "/stop", ""},
		{http.MethodPost, citus + "/start", ""},
		{http.MethodDelete, citus, ""},
		{http.MethodPut, flex, flexBody},
		{http.MethodPut, flex, flexBody},
		{http.MethodPatch, flex, `{"properties":{"storage":{"storageSizeGB":64}}}`},
		{http.MethodPost, flex + "/restart", ""},
		{http.MethodPut, flex + "/databases/db", `{"properties":{"charset":"UTF8","collation":"en_US.utf8"}}`},
		{http.MethodDelete, flex + "/databases/db", ""},
		{http.MethodPut, flex + "/firewallRules/fw", `{"properties":{"startIpAddress":"10.0.0.1","endIpAddress":"10.0.0.2"}}`},
		{http.MethodDelete, flex + "/firewallRules/fw", ""},
		{http.MethodPut, flex + "/configurations/max_connections", `{"properties":{"value":"200","source":"user-override"}}`},
		{http.MethodPost, flex + "/stop", ""},
		{http.MethodPost, flex + "/start", ""},
		{http.MethodDelete, flex, ""},
		{http.MethodPut, "Microsoft.ServiceBus/namespaces/sb-golden", `{"location":"West US 2","sku":{"name":"Standard"}}`},
		{http.MethodPut, "Microsoft.ServiceBus/namespaces/sb-golden", `{"location":"West US 2","sku":{"name":"Standard"}}`},
		{http.MethodDelete, "Microsoft.ServiceBus/namespaces/sb-golden", ""},
		{
			http.MethodPut, vault, `{"location":"westus2","properties":{"tenantId":"00000000-0000-0000-0000-000000000000",` +
				`"sku":{"family":"A","name":"standard"},"accessPolicies":[]}}`,
		},
		{http.MethodDelete, vault, ""},
		{http.MethodPost, goldenSub + "/providers/Microsoft.KeyVault/locations/westus2/deletedVaults/golden-kv/purge", ""},
	}
}

func resourceManagerAsyncCalls() []asyncCall {
	const (
		template = `{"properties":{"mode":"Incremental","template":{"$schema":"https://schema.management.azure.com/schemas/` +
			`2019-04-01/deploymentTemplate.json#","contentVersion":"1.0.0.0","resources":[]}}}`
		deployment = goldenRG + "/providers/Microsoft.Resources/deployments/dep"
	)

	return []asyncCall{
		{http.MethodPut, deployment, template},
		{http.MethodPost, deployment + "/whatIf", template},
		{http.MethodDelete, deployment, ""},
		{
			http.MethodPut, "Microsoft.Storage/storageAccounts/goldenmoved",
			`{"location":"westus2","kind":"StorageV2","sku":{"name":"Standard_LRS"},"properties":{}}`,
		},
		{http.MethodPut, goldenSub + "/resourceGroups/rg2", `{` + goldenLoc + `}`},
		{
			http.MethodPost, goldenRG + "/moveResources",
			`{"resources":["` + goldenRP + `Microsoft.Storage/storageAccounts/goldenmoved"],` +
				`"targetResourceGroup":"` + goldenSub + `/resourceGroups/rg2"}`,
		},
		{http.MethodDelete, goldenSub + "/resourceGroups/rg2", ""},
		{http.MethodDelete, goldenRG, ""},
	}
}

// TestAzureAsyncHeaderGoldens pins the long-running operation headers of every
// ARM write that sends them. Operation ids are "{id}" and query strings are
// left out: TestAzureSDKPollers follows the URLs.
func TestAzureAsyncHeaderGoldens(t *testing.T) {
	_, h, _ := goldenAssemble(t)
	setup := asyncCall{http.MethodPut, goldenRG, `{` + goldenLoc + `}`}

	var got strings.Builder

	calls := append([]asyncCall{setup}, computeAsyncCalls()...)
	calls = append(calls, networkAsyncCalls()...)
	calls = append(calls, platformAsyncCalls()...)
	calls = append(calls, resourceManagerAsyncCalls()...)

	for _, c := range calls {
		rec := serveAsync(h, c)
		fmt.Fprintf(&got, "%s %s\n  %d\n", c.method, strings.TrimPrefix(c.path, goldenSub), rec.Code)

		for _, name := range []string{"Azure-AsyncOperation", "Location"} {
			if v := asyncHeader(rec, name); v != "" {
				fmt.Fprintf(&got, "  %s: %s\n", name, maskOperation(t, v))
			}
		}

		if v := rec.Header().Get("Retry-After"); v != "" {
			fmt.Fprintf(&got, "  Retry-After: %s\n", v)
		}
	}

	if *updateAsyncHeaders {
		if err := os.WriteFile(asyncHeadersGolden, []byte(got.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(asyncHeadersGolden)
	if err != nil {
		t.Fatal(err)
	}

	gotLines, wantLines := strings.Split(got.String(), "\n"), strings.Split(string(want), "\n")
	for i := range min(len(gotLines), len(wantLines)) {
		if gotLines[i] != wantLines[i] {
			t.Fatalf("%s:%d: got %q, want %q", asyncHeadersGolden, i+1, gotLines[i], wantLines[i])
		}
	}

	if len(gotLines) != len(wantLines) {
		t.Fatalf("got %d lines, want %d", len(gotLines), len(wantLines))
	}
}

func serveAsync(h http.Handler, c asyncCall) *httptest.ResponseRecorder {
	path := c.path
	if !strings.HasPrefix(path, "/") {
		path = goldenRP + path
	}

	r := httptest.NewRequest(c.method, "http://127.0.0.1"+path+"?api-version=2099-01-01", strings.NewReader(c.body))
	r.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)

	return rec
}

// asyncHeader reads a header that may be kept in ARM's spelling.
func asyncHeader(rec *httptest.ResponseRecorder, name string) string {
	if v := rec.Header()[name]; len(v) > 0 {
		return v[0]
	}

	return rec.Header().Get(name)
}

// maskOperation returns the path of a poll URL with the operation id masked.
// A resource group delete is named after the group, so its id stays.
func maskOperation(t *testing.T, raw string) string {
	t.Helper()

	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}

	dir, id := u.Path[:strings.LastIndex(u.Path, "/")+1], u.Path[strings.LastIndex(u.Path, "/")+1:]
	if strings.HasSuffix(dir, "/operationresults/") && strings.HasPrefix(id, "rg") {
		return u.Path
	}

	return dir + "{id}"
}
