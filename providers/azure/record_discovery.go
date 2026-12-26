package azure

import (
	"cmp"
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/azure/eventgrid"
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

// record is what the inventory shows of a resource.
type record struct {
	at             scope.Scope
	name, location string
	tags           map[string]string
	// kind replaces the last segment of the ARM type when a service keeps
	// several kinds in one list.
	kind string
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
func (p *Provider) discover(rt resourceType, list func(context.Context) ([]record, error)) recordDiscovery {
	return func(ctx context.Context) ([]resourcediscovery.DiscoveredResource, error) {
		found, err := list(ctx)
		if err != nil {
			return nil, err
		}

		found = slices.DeleteFunc(found, func(r record) bool { return r.at.ResourceGroup == "" })

		return projectDiscovery(found, func(r *record) resourcediscovery.DiscoveredResource {
			typ, kind := rt.typ, rt.kind
			if r.kind != "" {
				typ, kind = r.kind, r.kind
			}

			return resourcediscovery.DiscoveredResource{
				Service: rt.service, Type: typ, ID: r.name, Region: r.location, Tags: r.tags,
				ARN: idgen.AzureID(cmp.Or(r.at.Subscription, p.SubscriptionID), r.at.ResourceGroup, rt.provider, kind, r.name),
			}
		}), nil
	}
}

// records projects the result of a driver's list.
func records[T any](items []T, err error, project func(*T) record) ([]record, error) {
	out := make([]record, 0, len(items))
	for i := range items {
		out = append(out, project(&items[i]))
	}

	return out, err
}

func inGroup(sub, rg string) scope.Scope { return scope.Scope{Subscription: sub, ResourceGroup: rg} }

// serviceBusResources lists the Service Bus namespaces.
func (p *Provider) serviceBusResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceServiceBus, resourcediscovery.TypeServiceBusNamespace, "Microsoft.ServiceBus", "namespaces",
		}, func(_ context.Context) ([]record, error) {
			items := p.ServiceBus.AllNamespaces()

			return records(items, nil, func(v *mqdriver.AzureNamespace) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// eventHubResources lists the Event Hubs namespaces.
func (p *Provider) eventHubResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceEventHub, resourcediscovery.TypeEventHubNamespace, "Microsoft.EventHub", "namespaces",
		}, func(_ context.Context) ([]record, error) {
			items := p.EventHub.AllNamespaces()

			return records(items, nil, func(v *ehdriver.Namespace) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// eventGridResources lists the topics, domains, system topics and namespaces of Event Grid.
func (p *Provider) eventGridResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceEventGrid, resourcediscovery.TypeEventGridTopic, "Microsoft.EventGrid", "topics",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.EventGrid.Mock.ListEventBuses(ctx, scope.Scope{})

			return records(items, err, func(v *ebdriver.EventBusInfo) record {
				return record{at: v.Scope, name: v.Name, location: v.Region, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceEventGrid, resourcediscovery.TypeEventGridDomain, "Microsoft.EventGrid", "domains",
		}, func(_ context.Context) ([]record, error) {
			items := p.EventGrid.AllDomains()

			return records(items, nil, func(v *ebdriver.EventGridDomain) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceEventGrid, resourcediscovery.TypeEventGridSystemTopic, "Microsoft.EventGrid", "systemTopics",
		}, func(_ context.Context) ([]record, error) {
			items := p.EventGrid.AllSystemTopics()

			return records(items, nil, func(v *ebdriver.EventGridSystemTopic) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceEventGrid, resourcediscovery.TypeEventGridNamespace, "Microsoft.EventGrid", "namespaces",
		}, func(_ context.Context) ([]record, error) {
			items := p.EventGrid.AllNamespaces()

			return records(items, nil, func(v **eventgrid.Namespace) record {
				ns := *v

				return record{at: inGroup(ns.Subscription, ns.ResourceGroup), name: ns.Name, location: ns.Location, tags: ns.Tags}
			})
		}),
	}
}

// synapseResources lists the Synapse workspaces.
func (p *Provider) synapseResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceSynapse, resourcediscovery.TypeSynapseWorkspace, "Microsoft.Synapse", "workspaces",
		}, func(_ context.Context) ([]record, error) {
			items := p.Synapse.AllWorkspaces()

			return records(items, nil, func(v *synapsedriver.Workspace) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// kustoResources lists the Kusto clusters.
func (p *Provider) kustoResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceKusto, resourcediscovery.TypeKustoCluster, "Microsoft.Kusto", "clusters",
		}, func(_ context.Context) ([]record, error) {
			items := p.Kusto.AllClusters()

			return records(items, nil, func(v *kustodriver.Cluster) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// dataFactoryResources lists the data factories.
func (p *Provider) dataFactoryResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceDataFactory, resourcediscovery.TypeDataFactory, "Microsoft.DataFactory", "factories",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.DataFactory.Mock.ListFactories(ctx)

			return records(items, err, func(v *dfdriver.Factory) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// searchResources lists the search services.
func (p *Provider) searchResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceSearch, resourcediscovery.TypeSearchService, "Microsoft.Search", "searchServices",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.Search.Mock.ListServices(ctx)

			return records(items, err, func(v *searchdriver.Service) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// containerInstancesResources lists the container groups.
func (p *Provider) containerInstancesResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceContainerInstances, resourcediscovery.TypeContainerGroup, "Microsoft.ContainerInstance", "containerGroups",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.ContainerInstances.Mock.ListContainerGroups(ctx, scope.Scope{})

			return records(items, err, func(v *cidriver.ContainerGroup) record {
				return record{at: v.Scope, name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// cassandraResources lists the managed Cassandra clusters.
func (p *Provider) cassandraResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceManagedCassandra, resourcediscovery.TypeCassandraCluster, "Microsoft.DocumentDB", "cassandraClusters",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.ManagedCassandra.Mock.ListClustersBySubscription(ctx)

			return records(items, err, func(v *mcdriver.Cluster) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// cosmosPostgreSQLResources lists the Cosmos DB for PostgreSQL clusters.
func (p *Provider) cosmosPostgreSQLResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceCosmosPostgreSQL, resourcediscovery.TypeCosmosPostgreSQLCluster, "Microsoft.DBforPostgreSQL", "serverGroupsv2",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.CosmosPostgreSQL.Mock.ListClustersBySubscription(ctx)

			return records(items, err, func(v *cpgdriver.Cluster) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// appInsightsResources lists the Application Insights components.
func (p *Provider) appInsightsResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceApplicationInsights, resourcediscovery.TypeApplicationInsights, "Microsoft.Insights", "components",
		}, func(_ context.Context) ([]record, error) {
			items := p.AppInsights.AllComponents()

			return records(items, nil, func(v *aidriver.Component) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// insightsResources lists the action groups, alerts and other resources of Azure Monitor.
func (p *Provider) insightsResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceInsights, "", "Microsoft.Insights", "",
		}, func(_ context.Context) ([]record, error) {
			items := p.Insights.AllResources()

			return records(items, nil, func(v *insightsdriver.Resource) record {
				return record{at: inGroup(v.Subscription, v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags, kind: v.Type}
			})
		}),
	}
}

// frontDoorResources lists the Front Door profiles.
func (p *Provider) frontDoorResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceFrontDoor, resourcediscovery.TypeFrontDoorProfile, "Microsoft.Cdn", "profiles",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.FrontDoor.Mock.ListProfiles(ctx, "")

			return records(items, err, func(v *fddriver.AzureFrontDoorProfile) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// appGatewayResources lists the application gateways.
func (p *Provider) appGatewayResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeApplicationGateway, "Microsoft.Network", "applicationGateways",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.AppGateway.Mock.ListAzureApplicationGateways(ctx, "")

			return records(items, err, func(v *agdriver.AzureAppGateway) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// firewallResources lists the firewalls and firewall policies.
func (p *Provider) firewallResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeFirewall, "Microsoft.Network", "azureFirewalls",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.Firewall.Mock.ListAzureFirewalls(ctx, "")

			return records(items, err, func(v *fwdriver.AzureFirewall) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeFirewallPolicy, "Microsoft.Network", "firewallPolicies",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.Firewall.Mock.ListFirewallPolicies(ctx, "")

			return records(items, err, func(v *fwdriver.FirewallPolicy) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// bastionResources lists the bastion hosts.
func (p *Provider) bastionResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeBastionHost, "Microsoft.Network", "bastionHosts",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.Bastion.Mock.ListBastionHosts(ctx, "")

			return records(items, err, func(v *bastiondriver.BastionHost) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// privateDNSResources lists the private DNS zones.
func (p *Provider) privateDNSResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypePrivateDNSZone, "Microsoft.Network", "privateDnsZones",
		}, func(ctx context.Context) ([]record, error) {
			items, err := p.PrivateDNS.Mock.ListPrivateZones(ctx, "")

			return records(items, err, func(v *pdnsdriver.PrivateZone) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
	}
}

// networkResources lists the gateways, private links and other network resources that only Azure has.
func (p *Provider) networkResources() []resourcediscovery.GenericResources {
	return []resourcediscovery.GenericResources{
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeVirtualNetworkGateway, "Microsoft.Network", "virtualNetworkGateways",
		}, func(ctx context.Context) ([]record, error) {
			items := p.VNet.Mock.ListAzureVirtualNetworkGateways(ctx, "")

			return records(items, nil, func(v *netdriver.AzureVirtualNetworkGateway) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeLocalNetworkGateway, "Microsoft.Network", "localNetworkGateways",
		}, func(ctx context.Context) ([]record, error) {
			items := p.VNet.Mock.ListAzureLocalNetworkGateways(ctx, "")

			return records(items, nil, func(v *netdriver.AzureLocalNetworkGateway) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypeVirtualNetworkGatewayConnection, "Microsoft.Network", "connections",
		}, func(ctx context.Context) ([]record, error) {
			items := p.VNet.Mock.ListAzureVirtualNetworkGatewayConnections(ctx, "")

			return records(items, nil, func(v *netdriver.AzureVirtualNetworkGatewayConnection) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypePrivateEndpoint, "Microsoft.Network", "privateEndpoints",
		}, func(ctx context.Context) ([]record, error) {
			items := p.VNet.Mock.ListAzurePrivateEndpoints(ctx, "")

			return records(items, nil, func(v *netdriver.AzurePrivateEndpoint) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, resourcediscovery.TypePrivateLinkService, "Microsoft.Network", "privateLinkServices",
		}, func(ctx context.Context) ([]record, error) {
			items := p.VNet.Mock.ListAzurePrivateLinkServices(ctx, "")

			return records(items, nil, func(v *netdriver.AzurePrivateLinkService) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags}
			})
		}),
		p.discover(resourceType{
			resourcediscovery.ServiceNetworking, "", "Microsoft.Network", "",
		}, func(_ context.Context) ([]record, error) {
			items := p.VNet.AllNetworkResources()

			return records(items, nil, func(v *netdriver.AzureNetworkResource) record {
				return record{at: inGroup("", v.ResourceGroup), name: v.Name, location: v.Location, tags: v.Tags, kind: v.Type}
			})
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
