package azure

import (
	"cmp"
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/azure/insights"
	"github.com/stackshy/cloudemu/v2/providers/azure/monitor"
	agdriver "github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
	fwdriver "github.com/stackshy/cloudemu/v2/services/azurefirewall/driver"
	searchdriver "github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
	bastiondriver "github.com/stackshy/cloudemu/v2/services/bastion/driver"
	cidriver "github.com/stackshy/cloudemu/v2/services/containerinstances/driver"
	cpgdriver "github.com/stackshy/cloudemu/v2/services/cosmospostgresql/driver"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	ehdriver "github.com/stackshy/cloudemu/v2/services/eventhub/driver"
	fddriver "github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
	insightsdriver "github.com/stackshy/cloudemu/v2/services/insights/driver"
	aidriver "github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
	kustodriver "github.com/stackshy/cloudemu/v2/services/kusto/driver"
	mcdriver "github.com/stackshy/cloudemu/v2/services/managedcassandra/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	pdnsdriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/scope"
	synapsedriver "github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

const (
	providerEventGrid = "Microsoft.EventGrid"
	providerInsights  = insightsdriver.ProviderInsights
	providerNetwork   = "Microsoft.Network"
	kindNamespaces    = "namespaces"
)

// record is what the inventory shows of a resource.
type record struct {
	at             scope.Scope
	name, location string
	tags           map[string]string
	// kind and provider replace the ones of the ARM type when a service keeps
	// several types in one list.
	kind, provider string
}

// resourceType is a type of the inventory and the ARM type it stands for.
type resourceType struct{ service, typ, provider, kind string }

// recordDiscovery lists the resources of one type.
type recordDiscovery func(ctx context.Context) ([]resourcediscovery.DiscoveredResource, error)

// DiscoverResources implements resourcediscovery.GenericResources.
func (d recordDiscovery) DiscoverResources(ctx context.Context) ([]resourcediscovery.DiscoveredResource, error) {
	return d(ctx)
}

// discover lists what list returns as resources of type rt. A record without a
// subscription is in the default one, and one without a resource group is not
// an ARM resource and stays out.
func discover[T any](
	p *Provider, rt resourceType, list func(context.Context) ([]T, error), project func(*T) record,
) recordDiscovery {
	return func(ctx context.Context) ([]resourcediscovery.DiscoveredResource, error) {
		items, err := list(ctx)
		if err != nil {
			return nil, err
		}

		out := make([]resourcediscovery.DiscoveredResource, 0, len(items))

		for i := range items {
			r := project(&items[i])
			if r.at.ResourceGroup == "" {
				continue
			}

			out = append(out, resourcediscovery.DiscoveredResource{
				Service: rt.service, Type: cmp.Or(r.kind, rt.typ), ID: r.name, Region: r.location, Tags: r.tags,
				ARN: idgen.AzureID(cmp.Or(r.at.Subscription, p.SubscriptionID), r.at.ResourceGroup,
					cmp.Or(r.provider, rt.provider), cmp.Or(r.kind, rt.kind), r.name),
			})
		}

		return out, nil
	}
}

// always turns a list that cannot fail into one for discover.
func always[T any](list func() []T) func(context.Context) ([]T, error) {
	return func(context.Context) ([]T, error) { return list(), nil }
}

// everyGroup turns a list by resource group into one of all groups.
func everyGroup[T any](list func(context.Context, string) ([]T, error)) func(context.Context) ([]T, error) {
	return func(ctx context.Context) ([]T, error) { return list(ctx, "") }
}

func inGroup(sub, rg string) scope.Scope { return scope.Scope{Subscription: sub, ResourceGroup: rg} }

// serviceBusResources lists the Service Bus namespaces.
func (p *Provider) serviceBusResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceServiceBus, resourcediscovery.TypeServiceBusNamespace, "Microsoft.ServiceBus", kindNamespaces,
		},
			always(p.ServiceBus.AllNamespaces), func(v *mqdriver.AzureNamespace) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// eventHubResources lists the Event Hubs namespaces.
func (p *Provider) eventHubResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceEventHub, resourcediscovery.TypeEventHubNamespace, "Microsoft.EventHub", kindNamespaces,
		},
			always(p.EventHub.AllNamespaces), func(v *ehdriver.Namespace) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// eventGridResources lists the topics, domains, system topics and namespaces of Event Grid.
func (p *Provider) eventGridResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceEventGrid, resourcediscovery.TypeEventGridTopic, providerEventGrid, "topics",
		},
			func(ctx context.Context) ([]ebdriver.EventBusInfo, error) {
				return p.EventGrid.Mock.ListEventBuses(ctx, scope.Scope{})
			}, func(v *ebdriver.EventBusInfo) record {
				return record{at: v.Scope, name: v.Name, location: v.Region, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceEventGrid, resourcediscovery.TypeEventGridDomain, providerEventGrid, "domains",
		},
			always(p.EventGrid.AllDomains), func(v *ebdriver.EventGridDomain) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceEventGrid, resourcediscovery.TypeEventGridSystemTopic, providerEventGrid, "systemTopics",
		},
			always(p.EventGrid.AllSystemTopics), func(v *ebdriver.EventGridSystemTopic) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceEventGrid, resourcediscovery.TypeEventGridNamespace, providerEventGrid, kindNamespaces,
		},
			always(p.EventGrid.AllNamespaces), func(v *ebdriver.EventGridNamespace) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// synapseResources lists the Synapse workspaces.
func (p *Provider) synapseResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceSynapse, resourcediscovery.TypeSynapseWorkspace, "Microsoft.Synapse", "workspaces",
		},
			always(p.Synapse.AllWorkspaces), func(v *synapsedriver.Workspace) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// kustoResources lists the Kusto clusters.
func (p *Provider) kustoResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceKusto, resourcediscovery.TypeKustoCluster, "Microsoft.Kusto", "clusters",
		},
			always(p.Kusto.AllClusters), func(v *kustodriver.Cluster) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// dataFactoryResources lists the data factories.
func (p *Provider) dataFactoryResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceDataFactory, resourcediscovery.TypeDataFactory, "Microsoft.DataFactory", "factories",
		},
			p.DataFactory.Mock.ListFactories, func(v *dfdriver.Factory) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// searchResources lists the search services.
func (p *Provider) searchResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceSearch, resourcediscovery.TypeSearchService, "Microsoft.Search", "searchServices",
		},
			p.Search.Mock.ListServices, func(v *searchdriver.Service) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// containerInstancesResources lists the container groups.
func (p *Provider) containerInstancesResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceContainerInstances, resourcediscovery.TypeContainerGroup, "Microsoft.ContainerInstance", "containerGroups",
		},
			func(ctx context.Context) ([]cidriver.ContainerGroup, error) {
				return p.ContainerInstances.Mock.ListContainerGroups(ctx, scope.Scope{})
			}, func(v *cidriver.ContainerGroup) record {
				return record{at: v.Scope, name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// cassandraResources lists the managed Cassandra clusters.
func (p *Provider) cassandraResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceManagedCassandra, resourcediscovery.TypeCassandraCluster, "Microsoft.DocumentDB", "cassandraClusters",
		},
			p.ManagedCassandra.Mock.ListClustersBySubscription, func(v *mcdriver.Cluster) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// cosmosPostgreSQLResources lists the Cosmos DB for PostgreSQL clusters.
func (p *Provider) cosmosPostgreSQLResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceCosmosPostgreSQL, resourcediscovery.TypeCosmosPostgreSQLCluster, "Microsoft.DBforPostgreSQL", "serverGroupsv2",
		},
			p.CosmosPostgreSQL.Mock.ListClustersBySubscription, func(v *cpgdriver.Cluster) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// appInsightsResources lists the Application Insights components.
func (p *Provider) appInsightsResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceApplicationInsights, resourcediscovery.TypeApplicationInsights, providerInsights, "components",
		},
			always(p.AppInsights.AllComponents), func(v *aidriver.Component) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// insightsResources lists the action groups, alerts and other resources of Azure Monitor.
func (p *Provider) insightsResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceInsights, "", providerInsights, "",
		},
			always(p.Insights.AllResources), func(v *insightsdriver.Resource) record {
				return record{
					at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags,
					kind: v.Type, provider: insights.ProviderOf(v.Type),
				}
			}),
	}
}

// frontDoorResources lists the Front Door profiles.
func (p *Provider) frontDoorResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceFrontDoor, resourcediscovery.TypeFrontDoorProfile, "Microsoft.Cdn", "profiles",
		},
			everyGroup(p.FrontDoor.Mock.ListProfiles), func(v *fddriver.AzureFrontDoorProfile) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// appGatewayResources lists the application gateways.
func (p *Provider) appGatewayResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeApplicationGateway, providerNetwork, "applicationGateways",
		},
			everyGroup(p.AppGateway.Mock.ListAzureApplicationGateways), func(v *agdriver.AzureAppGateway) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// firewallResources lists the firewalls and firewall policies.
func (p *Provider) firewallResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeFirewall, providerNetwork, "azureFirewalls",
		},
			everyGroup(p.Firewall.Mock.ListAzureFirewalls), func(v *fwdriver.AzureFirewall) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeFirewallPolicy, providerNetwork, "firewallPolicies",
		},
			everyGroup(p.Firewall.Mock.ListFirewallPolicies), func(v *fwdriver.FirewallPolicy) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// bastionResources lists the bastion hosts.
func (p *Provider) bastionResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeBastionHost, providerNetwork, "bastionHosts",
		},
			everyGroup(p.Bastion.Mock.ListBastionHosts), func(v *bastiondriver.BastionHost) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// privateDNSResources lists the private DNS zones.
func (p *Provider) privateDNSResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypePrivateDNSZone, providerNetwork, "privateDnsZones",
		},
			everyGroup(p.PrivateDNS.Mock.ListPrivateZones), func(v *pdnsdriver.PrivateZone) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
	}
}

// networkResources lists the gateways, private links and other network resources that only Azure has.
func (p *Provider) networkResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeVirtualNetworkGateway, providerNetwork, "virtualNetworkGateways",
		},
			func(ctx context.Context) ([]netdriver.AzureVirtualNetworkGateway, error) {
				return p.VNet.Mock.ListAzureVirtualNetworkGateways(ctx, ""), nil
			}, func(v *netdriver.AzureVirtualNetworkGateway) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeLocalNetworkGateway, providerNetwork, "localNetworkGateways",
		},
			func(ctx context.Context) ([]netdriver.AzureLocalNetworkGateway, error) {
				return p.VNet.Mock.ListAzureLocalNetworkGateways(ctx, ""), nil
			}, func(v *netdriver.AzureLocalNetworkGateway) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeVirtualNetworkGatewayConnection, providerNetwork, "connections",
		},
			func(ctx context.Context) ([]netdriver.AzureVirtualNetworkGatewayConnection, error) {
				return p.VNet.Mock.ListAzureVirtualNetworkGatewayConnections(ctx, ""), nil
			}, func(v *netdriver.AzureVirtualNetworkGatewayConnection) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypePrivateEndpoint, providerNetwork, "privateEndpoints",
		},
			func(ctx context.Context) ([]netdriver.AzurePrivateEndpoint, error) {
				return p.VNet.Mock.ListAzurePrivateEndpoints(ctx, ""), nil
			}, func(v *netdriver.AzurePrivateEndpoint) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypePrivateLinkService, providerNetwork, "privateLinkServices",
		},
			func(ctx context.Context) ([]netdriver.AzurePrivateLinkService, error) {
				return p.VNet.Mock.ListAzurePrivateLinkServices(ctx, ""), nil
			}, func(v *netdriver.AzurePrivateLinkService) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			}),
		discover(p, resourceType{
			resourcediscovery.ServiceNetworking, "", providerNetwork, "",
		},
			always(p.VNet.AllNetworkResources), func(v *netdriver.AzureNetworkResource) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags, kind: v.Type}
			}),
	}
}

// alarmDiscovery lists the alarms made through the monitoring API. The alarm
// behind a metric alert is not one: insightsResources lists the alert.
type alarmDiscovery struct {
	*monitor.Mock
	alerts *insights.Mock
}

// DescribeAlarms implements the monitoring driver.
func (d alarmDiscovery) DescribeAlarms(ctx context.Context, names []string) ([]mondriver.AlarmInfo, error) {
	alarms, err := d.Mock.DescribeAlarms(ctx, names)
	if err != nil {
		return nil, err
	}

	alerts := map[string]bool{}

	for _, r := range d.alerts.AllResources() {
		if r.Type == insightsdriver.TypeMetricAlerts {
			alerts[r.Name] = true
		}
	}

	return slices.DeleteFunc(alarms, func(a mondriver.AlarmInfo) bool { return alerts[a.Name] }), nil
}
