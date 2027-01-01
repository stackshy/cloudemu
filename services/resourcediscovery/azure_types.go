package resourcediscovery

import "fmt"

// The services and types of the Azure resources that only Azure has. Each pair
// names one ARM type, which server/azure/resourcegraph maps it to.
const (
	ServiceEventHub            = "eventhub"
	ServiceServiceBus          = "servicebus"
	ServiceEventGrid           = "eventgrid"
	ServiceSynapse             = "synapse"
	ServiceKusto               = "kusto"
	ServiceDataFactory         = "datafactory"
	ServiceSearch              = "search"
	ServiceContainerInstances  = "containerinstances"
	ServiceManagedCassandra    = "managedcassandra"
	ServiceCosmosPostgreSQL    = "cosmospostgresql"
	ServiceApplicationInsights = "applicationinsights"
	ServiceInsights            = "insights"
	ServiceFrontDoor           = "frontdoor"

	TypeEventHubNamespace       = "Namespace"
	TypeServiceBusNamespace     = "Namespace"
	TypeEventGridTopic          = "Topic"
	TypeEventGridDomain         = "Domain"
	TypeEventGridSystemTopic    = "SystemTopic"
	TypeEventGridNamespace      = "Namespace"
	TypeSynapseWorkspace        = "Workspace"
	TypeKustoCluster            = "Cluster"
	TypeDataFactory             = "Factory"
	TypeSearchService           = "Service"
	TypeContainerGroup          = "ContainerGroup"
	TypeCassandraCluster        = "Cluster"
	TypeCosmosPostgreSQLCluster = "Cluster"
	TypeApplicationInsights     = "Component"
	TypeFrontDoorProfile        = "Profile"

	// These are under ServiceNetworking.
	TypeApplicationGateway              = "ApplicationGateway"
	TypeFirewall                        = "Firewall"
	TypeFirewallPolicy                  = "FirewallPolicy"
	TypeBastionHost                     = "BastionHost"
	TypePrivateDNSZone                  = "PrivateDnsZone"
	TypeVirtualNetworkGateway           = "VirtualNetworkGateway"
	TypeLocalNetworkGateway             = "LocalNetworkGateway"
	TypeVirtualNetworkGatewayConnection = "VirtualNetworkGatewayConnection"
	TypePrivateEndpoint                 = "PrivateEndpoint"
	TypePrivateLinkService              = "PrivateLinkService"
)

// ProvisioningState is the Azure provisioningState of the resource, Succeeded
// for one that records none.
func (r *Resource) ProvisioningState() string {
	// An adapter may store its own string type, so the text decides if it is empty.
	if v := r.Properties["provisioningState"]; v != nil {
		if state := fmt.Sprint(v); state != "" {
			return state
		}
	}

	return "Succeeded"
}
