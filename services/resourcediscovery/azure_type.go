package resourcediscovery

import "strings"

// typeMetricAlerts is the type of a metric alert and of the alarm behind one.
const typeMetricAlerts = "microsoft.insights/metricalerts"

// azureTypes maps the (service, type) pair of a Resource to its ARM type, in the
// lower case a Resource Graph response has.
var azureTypes = map[string]string{ //nolint:gochecknoglobals // static lookup table
	"compute/Instance":                           "microsoft.compute/virtualmachines",
	"compute/Volume":                             "microsoft.compute/disks",
	"compute/Snapshot":                           "microsoft.compute/snapshots",
	"compute/ScaleSet":                           "microsoft.compute/virtualmachinescalesets",
	"compute/SqlVirtualMachine":                  "microsoft.sqlvirtualmachine/sqlvirtualmachines",
	"networking/VPC":                             "microsoft.network/virtualnetworks",
	"networking/Subnet":                          "microsoft.network/subnets",
	"networking/SecurityGroup":                   "microsoft.network/networksecuritygroups",
	"networking/NetworkInterface":                "microsoft.network/networkinterfaces",
	"networking/ElasticIP":                       "microsoft.network/publicipaddresses",
	"storage/Bucket":                             "microsoft.storage/storageaccounts",
	"database/Table":                             "microsoft.documentdb/databaseaccounts",
	"serverless/Function":                        "microsoft.web/sites",
	"appservice/AppServicePlan":                  "microsoft.web/serverfarms",
	"databricks/Workspace":                       "microsoft.databricks/workspaces",
	"kubernetes/Cluster":                         "microsoft.containerservice/managedclusters",
	"kubernetes/NodeGroup":                       "microsoft.containerservice/managedclusters/agentpools",
	"relationaldb/SqlServer":                     "microsoft.sql/servers",
	"relationaldb/SqlManagedInstance":            "microsoft.sql/managedinstances",
	"relationaldb/SqlDatabase":                   "microsoft.sql/servers/databases",
	"relationaldb/MySqlFlexibleServer":           "microsoft.dbformysql/flexibleservers",
	"relationaldb/PostgresFlexibleServer":        "microsoft.dbforpostgresql/flexibleservers",
	"secrets/Secret":                             "microsoft.keyvault/vaults/secrets",
	"secrets/Vault":                              "microsoft.keyvault/vaults",
	"containerregistry/Registry":                 "microsoft.containerregistry/registries",
	"messagequeue/Queue":                         "microsoft.servicebus/namespaces/queues",
	"notification/Topic":                         "microsoft.notificationhubs/namespaces/notificationhubs",
	"dns/Zone":                                   "microsoft.network/dnszones",
	"logging/LogGroup":                           "microsoft.operationalinsights/workspaces",
	"cache/CacheCluster":                         "microsoft.cache/redis",
	"loadbalancer/LoadBalancer":                  "microsoft.network/loadbalancers",
	"monitoring/Alarm":                           typeMetricAlerts,
	"iam/UserAssignedIdentity":                   "microsoft.managedidentity/userassignedidentities",
	"iam/Role":                                   "microsoft.authorization/roledefinitions",
	"networking/NatGateway":                      "microsoft.network/natgateways",
	"networking/ApplicationSecurityGroup":        "microsoft.network/applicationsecuritygroups",
	"networking/PublicIPPrefix":                  "microsoft.network/publicipprefixes",
	"networking/RouteTable":                      "microsoft.network/routetables",
	"networking/PeeringConnection":               "microsoft.network/virtualnetworks/virtualnetworkpeerings",
	"machinelearningservices/Workspace":          "microsoft.machinelearningservices/workspaces",
	"machinelearningservices/Endpoint":           "microsoft.machinelearningservices/workspaces/onlineendpoints",
	"cognitiveservices/Account":                  "microsoft.cognitiveservices/accounts",
	"containerapps/ManagedEnvironment":           "microsoft.app/managedenvironments",
	"containerapps/ContainerApp":                 "microsoft.app/containerapps",
	"containerapps/ContainerAppJob":              "microsoft.app/jobs",
	"loadtesting/LoadTest":                       "microsoft.loadtestservice/loadtests",
	"signalr/SignalR":                            "microsoft.signalrservice/signalr",
	"webpubsub/WebPubSub":                        "microsoft.signalrservice/webpubsub",
	"communication/CommunicationService":         "microsoft.communication/communicationservices",
	"digitaltwins/DigitalTwinsInstance":          "microsoft.digitaltwins/digitaltwinsinstances",
	"managedgrafana/Grafana":                     "microsoft.dashboard/grafana",
	"devcenter/DevCenter":                        "microsoft.devcenter/devcenters",
	"purview/Account":                            "microsoft.purview/accounts",
	"chaosstudio/Experiment":                     "microsoft.chaos/experiments",
	"elasticsan/ElasticSan":                      "microsoft.elasticsan/elasticsans",
	"managedlustre/AmlFilesystem":                "microsoft.storagecache/amlfilesystems",
	"appconfiguration/ConfigurationStore":        "microsoft.appconfiguration/configurationstores",
	"redisenterprise/RedisEnterprise":            "microsoft.cache/redisenterprise",
	"healthcareapis/Workspace":                   "microsoft.healthcareapis/workspaces",
	"mongocluster/MongoCluster":                  "microsoft.documentdb/mongoclusters",
	"batch/BatchAccount":                         "microsoft.batch/batchaccounts",
	"streamanalytics/StreamingJob":               "microsoft.streamanalytics/streamingjobs",
	"recoveryservices/Vault":                     "microsoft.recoveryservices/vaults",
	"iothub/IotHub":                              "microsoft.devices/iothubs",
	"apimanagement/Service":                      "microsoft.apimanagement/service",
	"logic/Workflow":                             "microsoft.logic/workflows",
	"eventhub/Namespace":                         "microsoft.eventhub/namespaces",
	"servicebus/Namespace":                       "microsoft.servicebus/namespaces",
	"eventgrid/Topic":                            "microsoft.eventgrid/topics",
	"eventgrid/Domain":                           "microsoft.eventgrid/domains",
	"eventgrid/SystemTopic":                      "microsoft.eventgrid/systemtopics",
	"eventgrid/Namespace":                        "microsoft.eventgrid/namespaces",
	"synapse/Workspace":                          "microsoft.synapse/workspaces",
	"kusto/Cluster":                              "microsoft.kusto/clusters",
	"datafactory/Factory":                        "microsoft.datafactory/factories",
	"search/Service":                             "microsoft.search/searchservices",
	"containerinstances/ContainerGroup":          "microsoft.containerinstance/containergroups",
	"managedcassandra/Cluster":                   "microsoft.documentdb/cassandraclusters",
	"cosmospostgresql/Cluster":                   "microsoft.dbforpostgresql/servergroupsv2",
	"applicationinsights/Component":              "microsoft.insights/components",
	"frontdoor/Profile":                          "microsoft.cdn/profiles",
	"networking/ApplicationGateway":              "microsoft.network/applicationgateways",
	"networking/Firewall":                        "microsoft.network/azurefirewalls",
	"networking/FirewallPolicy":                  "microsoft.network/firewallpolicies",
	"networking/BastionHost":                     "microsoft.network/bastionhosts",
	"networking/PrivateDnsZone":                  "microsoft.network/privatednszones",
	"networking/VirtualNetworkGateway":           "microsoft.network/virtualnetworkgateways",
	"networking/LocalNetworkGateway":             "microsoft.network/localnetworkgateways",
	"networking/VirtualNetworkGatewayConnection": "microsoft.network/connections",
	"networking/PrivateEndpoint":                 "microsoft.network/privateendpoints",
	"networking/PrivateLinkService":              "microsoft.network/privatelinkservices",
	"networking/networkWatchers":                 "microsoft.network/networkwatchers",
	"networking/ddosProtectionPlans":             "microsoft.network/ddosprotectionplans",
	"networking/virtualWans":                     "microsoft.network/virtualwans",
	"networking/ipGroups":                        "microsoft.network/ipgroups",
	"networking/serviceEndpointPolicies":         "microsoft.network/serviceendpointpolicies",
	"insights/metricAlerts":                      typeMetricAlerts,
	"insights/actionGroups":                      "microsoft.insights/actiongroups",
	"insights/activityLogAlerts":                 "microsoft.insights/activitylogalerts",
	"insights/autoscaleSettings":                 "microsoft.insights/autoscalesettings",
	"insights/scheduledQueryRules":               "microsoft.insights/scheduledqueryrules",
	"insights/dataCollectionRules":               "microsoft.insights/datacollectionrules",
	"insights/webtests":                          "microsoft.insights/webtests",
	"insights/solutions":                         "microsoft.operationsmanagement/solutions",
}

// AzureType returns the ARM type of a Resource's (Service, Type) pair, such as
// "microsoft.compute/virtualmachines" for "compute" and "Instance".
func AzureType(service, typ string) string {
	key := service + "/" + typ
	if azureType, ok := azureTypes[key]; ok {
		return azureType
	}

	return strings.ToLower(key)
}

// AzureResourceGroupOf returns the resource group in an Azure resource id, or
// "default" for an id without one.
func AzureResourceGroupOf(id string) string {
	const key = "/resourcegroups/"

	i := strings.Index(strings.ToLower(id), key)
	if i < 0 {
		return azureDefaultResourceGroup
	}

	rest := id[i+len(key):]
	if j := strings.IndexByte(rest, '/'); j >= 0 {
		return rest[:j]
	}

	return rest
}
