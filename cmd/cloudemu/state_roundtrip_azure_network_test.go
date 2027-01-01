//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armlocks"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// azureNetworkRows are the state round-trip rows of the Azure network and
// management services. Chaos Studio targets and capabilities are not served,
// so its row holds the experiment only.
func azureNetworkRows() []servetest.Case {
	locks := azRow("azure/managementlocks/group-lock", "rt-rg-locks", azLockParts("rt-rg-locks")...)
	locks.Check = azLockCheck

	return []servetest.Case{
		azRow("azure/appgateway/gateway", "rt-rg-appgw", azAppGatewayParts("rt-rg-appgw")...),
		azRow("azure/bastion/host", "rt-rg-bastion", azBastionParts("rt-rg-bastion")...),
		azRow("azure/dns/zone+record-set", "rt-rg-dns", azDNSParts("rt-rg-dns")...),
		azRow("azure/privatedns/zone+link+record-set", "rt-rg-pdns", azPrivateDNSParts("rt-rg-pdns")...),
		azRow("azure/firewall/policy+firewall", "rt-rg-fw", azFirewallParts("rt-rg-fw")...),
		azRow("azure/frontdoor/profile+endpoint+origin-group", "rt-rg-afd", azFrontDoorParts("rt-rg-afd")...),
		azRow("azure/lb/load-balancer", "rt-rg-lb", azLoadBalancerParts("rt-rg-lb")...),
		locks,
		azRow("azure/predefinedtags/name+value", "rt-rg-ptags", azPredefinedTagParts()...),
		azRow("azure/scopetags/group+subscription", "rt-rg-stags", azScopeTagParts("rt-rg-stags")...),
		azRow("azure/managedgrafana/workspace", "rt-rg-grafana", azGrafanaParts("rt-rg-grafana")...),
		azRow("azure/chaosstudio/experiment", "rt-rg-chaos", azChaosParts("rt-rg-chaos")...),
		azRow("azure/loadtesting/load-test", "rt-rg-lt", azLoadTestParts("rt-rg-lt")...),
	}
}

// azNetID is the id of a Microsoft.Network resource in group rg; rest is its
// type and name, with any child segments.
func azNetID(rg, rest string) *string {
	return to.Ptr(azGroupID(rg) + "/providers/Microsoft.Network/" + rest)
}

func azAppGatewayParts(rg string) []azPart {
	const name = "rt-appgw"

	child := func(rest string) *armnetwork.SubResource {
		return &armnetwork.SubResource{ID: azNetID(rg, "applicationGateways/"+name+"/"+rest)}
	}
	gateway := armnetwork.ApplicationGateway{
		Location: to.Ptr(azLocation), Tags: azTags("appgw"), Zones: []*string{to.Ptr("1"), to.Ptr("2")},
		Properties: &armnetwork.ApplicationGatewayPropertiesFormat{
			SKU: &armnetwork.ApplicationGatewaySKU{
				Name: to.Ptr(armnetwork.ApplicationGatewaySKUNameStandardV2), Tier: to.Ptr(armnetwork.ApplicationGatewayTierStandardV2),
				Capacity: to.Ptr[int32](3),
			},
			GatewayIPConfigurations: []*armnetwork.ApplicationGatewayIPConfiguration{{
				Name: to.Ptr("gwip"), Properties: &armnetwork.ApplicationGatewayIPConfigurationPropertiesFormat{
					Subnet: &armnetwork.SubResource{ID: azNetID(rg, "virtualNetworks/rt-vnet/subnets/appgw")},
				},
			}},
			FrontendIPConfigurations: []*armnetwork.ApplicationGatewayFrontendIPConfiguration{{
				Name: to.Ptr("public"), Properties: &armnetwork.ApplicationGatewayFrontendIPConfigurationPropertiesFormat{
					PublicIPAddress: &armnetwork.SubResource{ID: azNetID(rg, "publicIPAddresses/rt-pip")},
				},
			}},
			FrontendPorts: []*armnetwork.ApplicationGatewayFrontendPort{{
				Name: to.Ptr("http"), Properties: &armnetwork.ApplicationGatewayFrontendPortPropertiesFormat{Port: to.Ptr[int32](8080)},
			}},
			BackendAddressPools: []*armnetwork.ApplicationGatewayBackendAddressPool{{
				Name: to.Ptr("web"), Properties: &armnetwork.ApplicationGatewayBackendAddressPoolPropertiesFormat{
					BackendAddresses: []*armnetwork.ApplicationGatewayBackendAddress{{IPAddress: to.Ptr("10.0.1.4")}},
				},
			}},
			BackendHTTPSettingsCollection: []*armnetwork.ApplicationGatewayBackendHTTPSettings{{
				Name: to.Ptr("web"), Properties: &armnetwork.ApplicationGatewayBackendHTTPSettingsPropertiesFormat{
					Port: to.Ptr[int32](8081), Protocol: to.Ptr(armnetwork.ApplicationGatewayProtocolHTTP),
					CookieBasedAffinity: to.Ptr(armnetwork.ApplicationGatewayCookieBasedAffinityEnabled), RequestTimeout: to.Ptr[int32](45),
				},
			}},
			HTTPListeners: []*armnetwork.ApplicationGatewayHTTPListener{{
				Name: to.Ptr("http"), Properties: &armnetwork.ApplicationGatewayHTTPListenerPropertiesFormat{
					FrontendIPConfiguration: child("frontendIPConfigurations/public"), FrontendPort: child("frontendPorts/http"),
					Protocol: to.Ptr(armnetwork.ApplicationGatewayProtocolHTTP), HostName: to.Ptr("rt.example.com"),
				},
			}},
			RequestRoutingRules: []*armnetwork.ApplicationGatewayRequestRoutingRule{{
				Name: to.Ptr("all"), Properties: &armnetwork.ApplicationGatewayRequestRoutingRulePropertiesFormat{
					RuleType: to.Ptr(armnetwork.ApplicationGatewayRequestRoutingRuleTypeBasic), Priority: to.Ptr[int32](120),
					HTTPListener: child("httpListeners/http"), BackendAddressPool: child("backendAddressPools/web"),
					BackendHTTPSettings: child("backendHttpSettingsCollection/web"),
				},
			}},
		},
	}

	return []azPart{{
		name: "gateway", sent: gateway,
		put: azDo(armnetwork.NewApplicationGatewaysClient, func(ctx context.Context, c *armnetwork.ApplicationGatewaysClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, name, gateway, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armnetwork.NewApplicationGatewaysClient, func(ctx context.Context, c *armnetwork.ApplicationGatewaysClient) (any, error) {
			return c.Get(ctx, rg, name, nil)
		}),
	}}
}

func azBastionParts(rg string) []azPart {
	const name = "rt-bastion"

	host := armnetwork.BastionHost{
		Location: to.Ptr(azLocation), Tags: azTags("bastion"),
		SKU: &armnetwork.SKU{Name: to.Ptr(armnetwork.BastionHostSKUNameStandard)},
		Properties: &armnetwork.BastionHostPropertiesFormat{
			ScaleUnits: to.Ptr[int32](4), EnableTunneling: to.Ptr(true), EnableIPConnect: to.Ptr(true), DisableCopyPaste: to.Ptr(true),
			IPConfigurations: []*armnetwork.BastionHostIPConfiguration{{
				Name: to.Ptr("ip"), Properties: &armnetwork.BastionHostIPConfigurationPropertiesFormat{
					Subnet:          &armnetwork.SubResource{ID: azNetID(rg, "virtualNetworks/rt-vnet/subnets/AzureBastionSubnet")},
					PublicIPAddress: &armnetwork.SubResource{ID: azNetID(rg, "publicIPAddresses/rt-pip")},
				},
			}},
		},
	}

	return []azPart{{
		name: "bastion", sent: host,
		put: azDo(armnetwork.NewBastionHostsClient, func(ctx context.Context, c *armnetwork.BastionHostsClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, name, host, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armnetwork.NewBastionHostsClient, func(ctx context.Context, c *armnetwork.BastionHostsClient) (any, error) {
			return c.Get(ctx, rg, name, nil)
		}),
	}}
}

func azDNSParts(rg string) []azPart {
	const zoneName = "roundtrip.example.com"

	zone := armdns.Zone{Location: to.Ptr("global"), Tags: azTags("dns")}
	records := map[armdns.RecordType]armdns.RecordSet{
		armdns.RecordTypeA: {Properties: &armdns.RecordSetProperties{
			TTL: to.Ptr[int64](120), Metadata: map[string]*string{"owner": to.Ptr("web")},
			ARecords: []*armdns.ARecord{{IPv4Address: to.Ptr("203.0.113.5")}, {IPv4Address: to.Ptr("203.0.113.6")}},
		}},
		armdns.RecordTypeMX: {Properties: &armdns.RecordSetProperties{
			TTL: to.Ptr[int64](300), MxRecords: []*armdns.MxRecord{{Exchange: to.Ptr("mail.example.com"), Preference: to.Ptr[int32](10)}},
		}},
	}

	parts := []azPart{{
		name: "zone", sent: zone,
		put: azDo(armdns.NewZonesClient, func(ctx context.Context, c *armdns.ZonesClient) error {
			_, err := c.CreateOrUpdate(ctx, rg, zoneName, zone, nil)

			return err
		}),
		get: azRead(armdns.NewZonesClient, func(ctx context.Context, c *armdns.ZonesClient) (any, error) {
			return c.Get(ctx, rg, zoneName, nil)
		}),
	}}

	for _, rt := range []armdns.RecordType{armdns.RecordTypeA, armdns.RecordTypeMX} {
		parts = append(parts, azPart{
			name: "record" + string(rt), sent: records[rt],
			put: azDo(armdns.NewRecordSetsClient, func(ctx context.Context, c *armdns.RecordSetsClient) error {
				_, err := c.CreateOrUpdate(ctx, rg, zoneName, "www", rt, records[rt], nil)

				return err
			}),
			get: azRead(armdns.NewRecordSetsClient, func(ctx context.Context, c *armdns.RecordSetsClient) (any, error) {
				return c.Get(ctx, rg, zoneName, "www", rt, nil)
			}),
		})
	}

	return parts
}

func azPrivateDNSParts(rg string) []azPart {
	const api = "2020-06-01"

	zone := *azNetID(rg, "privateDnsZones/rt.internal")
	vnet := *azNetID(rg, "virtualNetworks/rt-pdns-vnet")

	return []azPart{
		azResource("vnet", vnet, "2023-09-01", armresources.GenericResource{
			Location:   to.Ptr(azLocation),
			Properties: map[string]any{"addressSpace": map[string]any{"addressPrefixes": []any{"10.60.0.0/16"}}},
		}),
		azResource("zone", zone, api, armresources.GenericResource{Location: to.Ptr("global"), Tags: azTags("privatedns")}),
		azResource("link", zone+"/virtualNetworkLinks/rt-link", api, armresources.GenericResource{
			Location: to.Ptr("global"), Tags: azTags("link"),
			Properties: map[string]any{"registrationEnabled": true, "virtualNetwork": map[string]any{"id": vnet}},
		}),
		azResource("record", zone+"/A/db", api, armresources.GenericResource{Properties: map[string]any{
			"ttl": 90, "metadata": map[string]any{"owner": "db"}, "aRecords": []any{map[string]any{"ipv4Address": "10.60.0.9"}},
		}}),
	}
}

func azFirewallParts(rg string) []azPart {
	const name, policyName = "rt-firewall", "rt-fw-policy"

	policy := armnetwork.FirewallPolicy{
		Location: to.Ptr(azLocation), Tags: azTags("fwpolicy"),
		Properties: &armnetwork.FirewallPolicyPropertiesFormat{
			SKU:             &armnetwork.FirewallPolicySKU{Tier: to.Ptr(armnetwork.FirewallPolicySKUTierPremium)},
			ThreatIntelMode: to.Ptr(armnetwork.AzureFirewallThreatIntelModeDeny),
			DNSSettings:     &armnetwork.DNSSettings{EnableProxy: to.Ptr(true), Servers: []*string{to.Ptr("10.0.0.4")}},
		},
	}
	firewall := armnetwork.AzureFirewall{
		Location: to.Ptr(azLocation), Tags: azTags("firewall"), Zones: []*string{to.Ptr("1"), to.Ptr("3")},
		Properties: &armnetwork.AzureFirewallPropertiesFormat{
			SKU: &armnetwork.AzureFirewallSKU{
				Name: to.Ptr(armnetwork.AzureFirewallSKUNameAZFWVnet), Tier: to.Ptr(armnetwork.AzureFirewallSKUTierPremium),
			},
			ThreatIntelMode: to.Ptr(armnetwork.AzureFirewallThreatIntelModeDeny),
			FirewallPolicy:  &armnetwork.SubResource{ID: azNetID(rg, "firewallPolicies/"+policyName)},
			IPConfigurations: []*armnetwork.AzureFirewallIPConfiguration{{
				Name: to.Ptr("ip"), Properties: &armnetwork.AzureFirewallIPConfigurationPropertiesFormat{
					Subnet:          &armnetwork.SubResource{ID: azNetID(rg, "virtualNetworks/rt-vnet/subnets/AzureFirewallSubnet")},
					PublicIPAddress: &armnetwork.SubResource{ID: azNetID(rg, "publicIPAddresses/rt-pip")},
				},
			}},
		},
	}

	return []azPart{
		{
			name: "policy", sent: policy,
			put: azDo(armnetwork.NewFirewallPoliciesClient, func(ctx context.Context, c *armnetwork.FirewallPoliciesClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, policyName, policy, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armnetwork.NewFirewallPoliciesClient, func(ctx context.Context, c *armnetwork.FirewallPoliciesClient) (any, error) {
				return c.Get(ctx, rg, policyName, nil)
			}),
		},
		{
			name: "firewall", sent: firewall,
			put: azDo(armnetwork.NewAzureFirewallsClient, func(ctx context.Context, c *armnetwork.AzureFirewallsClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, name, firewall, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armnetwork.NewAzureFirewallsClient, func(ctx context.Context, c *armnetwork.AzureFirewallsClient) (any, error) {
				return c.Get(ctx, rg, name, nil)
			}),
		},
	}
}

func azFrontDoorParts(rg string) []azPart {
	const api = "2024-02-01"

	id := azGroupID(rg) + "/providers/Microsoft.Cdn/profiles/rt-afd"

	return []azPart{
		azResource("profile", id, api, armresources.GenericResource{
			Location: to.Ptr("global"), Tags: azTags("frontdoor"),
			SKU:        &armresources.SKU{Name: to.Ptr("Premium_AzureFrontDoor")},
			Identity:   &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{"originResponseTimeoutSeconds": 45},
		}),
		azResource("endpoint", id+"/afdEndpoints/rt-endpoint", api, armresources.GenericResource{
			Location: to.Ptr("global"), Tags: azTags("endpoint"), Properties: map[string]any{"enabledState": "Disabled"},
		}),
		azResource("originGroup", id+"/originGroups/rt-origins", api, armresources.GenericResource{Properties: map[string]any{
			"loadBalancingSettings": map[string]any{
				"sampleSize": 5, "successfulSamplesRequired": 2, "additionalLatencyInMilliseconds": 40,
			},
			"healthProbeSettings": map[string]any{
				"probePath": "/healthz", "probeRequestType": "GET", "probeProtocol": "Https", "probeIntervalInSeconds": 60,
			},
			"sessionAffinityState": "Enabled",
		}}),
	}
}

func azLoadBalancerParts(rg string) []azPart {
	const name = "rt-lb"

	child := func(rest string) *armnetwork.SubResource {
		return &armnetwork.SubResource{ID: azNetID(rg, "loadBalancers/"+name+"/"+rest)}
	}
	balancer := armnetwork.LoadBalancer{
		Location: to.Ptr(azLocation), Tags: azTags("lb"),
		SKU: &armnetwork.LoadBalancerSKU{
			Name: to.Ptr(armnetwork.LoadBalancerSKUNameStandard), Tier: to.Ptr(armnetwork.LoadBalancerSKUTierRegional),
		},
		Properties: &armnetwork.LoadBalancerPropertiesFormat{
			FrontendIPConfigurations: []*armnetwork.FrontendIPConfiguration{{
				Name: to.Ptr("front"), Properties: &armnetwork.FrontendIPConfigurationPropertiesFormat{
					PrivateIPAddress: to.Ptr("10.0.2.8"), PrivateIPAllocationMethod: to.Ptr(armnetwork.IPAllocationMethodStatic),
					Subnet: &armnetwork.Subnet{ID: azNetID(rg, "virtualNetworks/rt-vnet/subnets/lb")},
				},
			}},
			BackendAddressPools: []*armnetwork.BackendAddressPool{{Name: to.Ptr("web")}},
			Probes: []*armnetwork.Probe{{
				Name: to.Ptr("alive"), Properties: &armnetwork.ProbePropertiesFormat{
					Protocol: to.Ptr(armnetwork.ProbeProtocolHTTP), Port: to.Ptr[int32](8080), RequestPath: to.Ptr("/healthz"),
					IntervalInSeconds: to.Ptr[int32](15), NumberOfProbes: to.Ptr[int32](3),
				},
			}},
			LoadBalancingRules: []*armnetwork.LoadBalancingRule{{
				Name: to.Ptr("http"), Properties: &armnetwork.LoadBalancingRulePropertiesFormat{
					Protocol: to.Ptr(armnetwork.TransportProtocolTCP), FrontendPort: to.Ptr[int32](80), BackendPort: to.Ptr[int32](8080),
					IdleTimeoutInMinutes: to.Ptr[int32](9), LoadDistribution: to.Ptr(armnetwork.LoadDistributionSourceIP),
					DisableOutboundSnat:     to.Ptr(true),
					FrontendIPConfiguration: child("frontendIPConfigurations/front"),
					BackendAddressPool:      child("backendAddressPools/web"), Probe: child("probes/alive"),
				},
			}},
		},
	}

	return []azPart{{
		name: "lb", sent: balancer,
		put: azDo(armnetwork.NewLoadBalancersClient, func(ctx context.Context, c *armnetwork.LoadBalancersClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, name, balancer, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armnetwork.NewLoadBalancersClient, func(ctx context.Context, c *armnetwork.LoadBalancersClient) (any, error) {
			return c.Get(ctx, rg, name, nil)
		}),
	}}
}

func azLockParts(rg string) []azPart {
	const name = "keep"

	lock := armlocks.ManagementLockObject{Properties: &armlocks.ManagementLockProperties{
		Level: to.Ptr(armlocks.LockLevelCanNotDelete), Notes: to.Ptr("kept across the round trip"),
		Owners: []*armlocks.ManagementLockOwner{{ApplicationID: to.Ptr("11111111-2222-3333-4444-555555555555")}},
	}}

	return []azPart{{
		name: "lock", sent: lock,
		put: azDo(armlocks.NewManagementLocksClient, func(ctx context.Context, c *armlocks.ManagementLocksClient) error {
			_, err := c.CreateOrUpdateAtResourceGroupLevel(ctx, rg, name, lock, nil)

			return err
		}),
		get: azRead(armlocks.NewManagementLocksClient, func(ctx context.Context, c *armlocks.ManagementLocksClient) (any, error) {
			return c.GetAtResourceGroupLevel(ctx, rg, name, nil)
		}),
	}}
}

// azLockCheck deletes the locked group: the restored lock must still refuse it.
func azLockCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c, err := armresources.NewResourceGroupsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return err
	}

	_, err = c.BeginDelete(ctx, r["group"], nil)

	var resp *azcore.ResponseError
	if !errors.As(err, &resp) || resp.StatusCode != http.StatusConflict || resp.ErrorCode != "ScopeLocked" {
		return fmt.Errorf("%w: delete of the locked group = %v, want 409 ScopeLocked", errMismatch, err)
	}

	return nil
}

func azPredefinedTagParts() []azPart {
	const name, value = "rt-cost-center", "platform"

	return []azPart{{
		name: "tag", sent: armresources.TagDetails{TagName: to.Ptr(name), Values: []*armresources.TagValue{{TagValue: to.Ptr(value)}}},
		put: azDo(armresources.NewTagsClient, func(ctx context.Context, c *armresources.TagsClient) error {
			if _, err := c.CreateOrUpdate(ctx, name, nil); err != nil {
				return err
			}

			_, err := c.CreateOrUpdateValue(ctx, name, value, nil)

			return err
		}),
		get: azRead(armresources.NewTagsClient, func(ctx context.Context, c *armresources.TagsClient) (any, error) {
			for pager := c.NewListPager(nil); pager.More(); {
				page, err := pager.NextPage(ctx)
				if err != nil {
					return nil, err
				}

				for _, t := range page.Value {
					if deref(t.TagName) == name {
						return t, nil
					}
				}
			}

			return nil, servetest.ErrNotFound
		}),
	}}
}

// azScopeTagParts tags the group and the subscription: a group's tags live on
// the group, and only a subscription's go to the scope store.
func azScopeTagParts(rg string) []azPart {
	return []azPart{
		azScopeTagPart("group", azGroupID(rg)),
		azScopeTagPart("subscription", "/subscriptions/"+azureSubscription),
	}
}

func azScopeTagPart(name, scope string) azPart {
	tags := armresources.TagsResource{Properties: &armresources.Tags{Tags: azTags("scope")}}

	return azPart{
		name: name, sent: tags,
		put: azDo(armresources.NewTagsClient, func(ctx context.Context, c *armresources.TagsClient) error {
			_, err := c.CreateOrUpdateAtScope(ctx, scope, tags, nil)

			return err
		}),
		get: azRead(armresources.NewTagsClient, func(ctx context.Context, c *armresources.TagsClient) (any, error) {
			return c.GetAtScope(ctx, scope, nil)
		}),
	}
}

func azGrafanaParts(rg string) []azPart {
	return []azPart{
		azResource("grafana", azGroupID(rg)+"/providers/Microsoft.Dashboard/grafana/rtgrafana", "2023-09-01",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("grafana"), SKU: &armresources.SKU{Name: to.Ptr("Standard")},
				Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
				Properties: map[string]any{
					"grafanaMajorVersion": "10", "apiKey": "Enabled", "deterministicOutboundIP": "Enabled", "zoneRedundancy": "Enabled",
					"publicNetworkAccess": "Disabled",
					"grafanaIntegrations": map[string]any{"azureMonitorWorkspaceIntegrations": []any{map[string]any{
						"azureMonitorWorkspaceResourceId": azGroupID(rg) + "/providers/Microsoft.Monitor/accounts/rt-amw",
					}}},
				},
			}),
	}
}

func azChaosParts(rg string) []azPart {
	target := azGroupID(rg) + "/providers/Microsoft.Compute/virtualMachines/rt-vm/providers/Microsoft.Chaos/targets/Microsoft-VirtualMachine"

	return []azPart{
		azResource("experiment", azGroupID(rg)+"/providers/Microsoft.Chaos/experiments/rt-experiment", "2023-11-01",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("chaos"),
				Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
				Properties: map[string]any{
					"selectors": []any{map[string]any{
						"id": "vms", "type": "List", "targets": []any{map[string]any{"id": target, "type": "ChaosTarget"}},
					}},
					"steps": []any{map[string]any{"name": "stop", "branches": []any{map[string]any{
						"name": "one", "actions": []any{map[string]any{
							"type": "continuous", "name": "urn:csci:microsoft:virtualMachine:shutdown/1.0", "selectorId": "vms",
							"duration": "PT10M", "parameters": []any{map[string]any{"key": "abruptShutdown", "value": "false"}},
						}},
					}}}},
				},
			}),
	}
}

func azLoadTestParts(rg string) []azPart {
	return []azPart{
		azResource("loadtest", azGroupID(rg)+"/providers/Microsoft.LoadTestService/loadTests/rt-loadtest", "2022-12-01",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("loadtest"),
				Identity:   &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
				Properties: map[string]any{"description": "round trip load test"},
			}),
	}
}
