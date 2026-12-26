// Package azure assembles CloudEmu's Azure-compatible HTTP server.
//
// New takes a Drivers bundle and returns a *server.Server preloaded with the
// handler for each non-nil driver. Consumers that want a single service can
// skip this package and register the handler directly on their own
// server.Server.
package azure

import (
	"fmt"
	"net/http"

	"github.com/stackshy/cloudemu/v2/config"
	armdeployprov "github.com/stackshy/cloudemu/v2/providers/azure/armdeployments"
	"github.com/stackshy/cloudemu/v2/providers/azure/handlerstate"
	insightsprov "github.com/stackshy/cloudemu/v2/providers/azure/insights"
	aiprov "github.com/stackshy/cloudemu/v2/providers/azure/insightscomponents"
	lockprov "github.com/stackshy/cloudemu/v2/providers/azure/managementlocks"
	"github.com/stackshy/cloudemu/v2/providers/azure/predefinedtags"
	"github.com/stackshy/cloudemu/v2/providers/azure/rpregistration"
	"github.com/stackshy/cloudemu/v2/providers/azure/tagsatscope"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/aad"
	"github.com/stackshy/cloudemu/v2/server/azure/acr"
	azureaiserver "github.com/stackshy/cloudemu/v2/server/azure/ai"
	aksserver "github.com/stackshy/cloudemu/v2/server/azure/aks"
	apimanagementsrv "github.com/stackshy/cloudemu/v2/server/azure/apimanagement"
	appconfigsrv "github.com/stackshy/cloudemu/v2/server/azure/appconfiguration"
	appinsightssrv "github.com/stackshy/cloudemu/v2/server/azure/appinsights"
	appgatewaysrv "github.com/stackshy/cloudemu/v2/server/azure/applicationgateway"
	aroserver "github.com/stackshy/cloudemu/v2/server/azure/aro"
	bastionsrv "github.com/stackshy/cloudemu/v2/server/azure/bastion"
	batchsrv "github.com/stackshy/cloudemu/v2/server/azure/batch"
	"github.com/stackshy/cloudemu/v2/server/azure/blobstorage"
	cachesrv "github.com/stackshy/cloudemu/v2/server/azure/cache"
	chaosstudiosrv "github.com/stackshy/cloudemu/v2/server/azure/chaosstudio"
	communicationsrv "github.com/stackshy/cloudemu/v2/server/azure/communication"
	containerappssrv "github.com/stackshy/cloudemu/v2/server/azure/containerapps"
	containerinstancessrv "github.com/stackshy/cloudemu/v2/server/azure/containerinstances"
	"github.com/stackshy/cloudemu/v2/server/azure/cosmosaccount"
	"github.com/stackshy/cloudemu/v2/server/azure/cosmosdb"
	"github.com/stackshy/cloudemu/v2/server/azure/cosmospostgresql"
	"github.com/stackshy/cloudemu/v2/server/azure/costmanagement"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/dbfs"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/gitcredentials"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/hostmeta"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/pipelines"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/queryhistory"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/repos"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/scim"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/secrets"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/serving"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/sqlwarehouses"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/token"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/ucstorage"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/unitycatalog"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/wsfs"
	datafactorysrv "github.com/stackshy/cloudemu/v2/server/azure/datafactory"
	deploymentssrv "github.com/stackshy/cloudemu/v2/server/azure/deployments"
	devcentersrv "github.com/stackshy/cloudemu/v2/server/azure/devcenter"
	digitaltwinssrv "github.com/stackshy/cloudemu/v2/server/azure/digitaltwins"
	"github.com/stackshy/cloudemu/v2/server/azure/disks"
	dnssrv "github.com/stackshy/cloudemu/v2/server/azure/dns"
	elasticsansrv "github.com/stackshy/cloudemu/v2/server/azure/elasticsan"
	eventgridsrv "github.com/stackshy/cloudemu/v2/server/azure/eventgrid"
	eventhubsrv "github.com/stackshy/cloudemu/v2/server/azure/eventhub"
	azurefirewallsrv "github.com/stackshy/cloudemu/v2/server/azure/firewall"
	frontdoorsrv "github.com/stackshy/cloudemu/v2/server/azure/frontdoor"
	"github.com/stackshy/cloudemu/v2/server/azure/functions"
	healthcareapissrv "github.com/stackshy/cloudemu/v2/server/azure/healthcareapis"
	"github.com/stackshy/cloudemu/v2/server/azure/iam"
	"github.com/stackshy/cloudemu/v2/server/azure/images"
	iothubsrv "github.com/stackshy/cloudemu/v2/server/azure/iothub"
	keyvaultsrv "github.com/stackshy/cloudemu/v2/server/azure/keyvault"
	kustosrv "github.com/stackshy/cloudemu/v2/server/azure/kusto"
	lbsrv "github.com/stackshy/cloudemu/v2/server/azure/loadbalancer"
	loadtestingsrv "github.com/stackshy/cloudemu/v2/server/azure/loadtesting"
	"github.com/stackshy/cloudemu/v2/server/azure/locks"
	loganalyticssrv "github.com/stackshy/cloudemu/v2/server/azure/loganalytics"
	logicsrv "github.com/stackshy/cloudemu/v2/server/azure/logic"
	"github.com/stackshy/cloudemu/v2/server/azure/managedcassandra"
	managedgrafanasrv "github.com/stackshy/cloudemu/v2/server/azure/managedgrafana"
	managedidentitysrv "github.com/stackshy/cloudemu/v2/server/azure/managedidentity"
	managedlustresrv "github.com/stackshy/cloudemu/v2/server/azure/managedlustre"
	mongoclustersrv "github.com/stackshy/cloudemu/v2/server/azure/mongocluster"
	"github.com/stackshy/cloudemu/v2/server/azure/monitor"
	"github.com/stackshy/cloudemu/v2/server/azure/mysqlflex"
	notificationhubssrv "github.com/stackshy/cloudemu/v2/server/azure/notificationhubs"
	"github.com/stackshy/cloudemu/v2/server/azure/postgresflex"
	privatednssrv "github.com/stackshy/cloudemu/v2/server/azure/privatedns"
	providerssrv "github.com/stackshy/cloudemu/v2/server/azure/providers"
	purviewsrv "github.com/stackshy/cloudemu/v2/server/azure/purview"
	"github.com/stackshy/cloudemu/v2/server/azure/queue"
	recoveryservicessrv "github.com/stackshy/cloudemu/v2/server/azure/recoveryservices"
	redisenterprisesrv "github.com/stackshy/cloudemu/v2/server/azure/redisenterprise"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegraph"
	"github.com/stackshy/cloudemu/v2/server/azure/resourcegroups"
	azuresearchserver "github.com/stackshy/cloudemu/v2/server/azure/search"
	"github.com/stackshy/cloudemu/v2/server/azure/servicebus"
	signalrsrv "github.com/stackshy/cloudemu/v2/server/azure/signalr"
	"github.com/stackshy/cloudemu/v2/server/azure/snapshots"
	"github.com/stackshy/cloudemu/v2/server/azure/sql"
	sqlvirtualmachinesrv "github.com/stackshy/cloudemu/v2/server/azure/sqlvirtualmachine"
	"github.com/stackshy/cloudemu/v2/server/azure/sshpublickeys"
	storageaccountsrv "github.com/stackshy/cloudemu/v2/server/azure/storageaccount"
	streamanalyticssrv "github.com/stackshy/cloudemu/v2/server/azure/streamanalytics"
	"github.com/stackshy/cloudemu/v2/server/azure/subscriptions"
	synapsesrv "github.com/stackshy/cloudemu/v2/server/azure/synapse"
	tablesrv "github.com/stackshy/cloudemu/v2/server/azure/tablestorage"
	tagssrv "github.com/stackshy/cloudemu/v2/server/azure/tags"
	"github.com/stackshy/cloudemu/v2/server/azure/tenants"
	"github.com/stackshy/cloudemu/v2/server/azure/virtualmachines"
	"github.com/stackshy/cloudemu/v2/server/azure/vnet"
	webpubsubsrv "github.com/stackshy/cloudemu/v2/server/azure/webpubsub"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	agdriver "github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
	azureaidriver "github.com/stackshy/cloudemu/v2/services/azureai/driver"
	fwdriver "github.com/stackshy/cloudemu/v2/services/azurefirewall/driver"
	azuresearchdriver "github.com/stackshy/cloudemu/v2/services/azuresearch/driver"
	bastiondriver "github.com/stackshy/cloudemu/v2/services/bastion/driver"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	acidriver "github.com/stackshy/cloudemu/v2/services/containerinstances/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	cpgdriver "github.com/stackshy/cloudemu/v2/services/cosmospostgresql/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	dbxdriver "github.com/stackshy/cloudemu/v2/services/databricks/driver"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
	dcdriver "github.com/stackshy/cloudemu/v2/services/devcenter/driver"
	dtdriver "github.com/stackshy/cloudemu/v2/services/digitaltwins/driver"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	esandriver "github.com/stackshy/cloudemu/v2/services/elasticsan/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	ehdriver "github.com/stackshy/cloudemu/v2/services/eventhub/driver"
	fddriver "github.com/stackshy/cloudemu/v2/services/frontdoor/driver"
	hcdriver "github.com/stackshy/cloudemu/v2/services/healthcareapis/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	iotdriver "github.com/stackshy/cloudemu/v2/services/iothub/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	ltdriver "github.com/stackshy/cloudemu/v2/services/loadtesting/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	logicdriver "github.com/stackshy/cloudemu/v2/services/logic/driver"
	mcdriver "github.com/stackshy/cloudemu/v2/services/managedcassandra/driver"
	mgdriver "github.com/stackshy/cloudemu/v2/services/managedgrafana/driver"
	midriver "github.com/stackshy/cloudemu/v2/services/managedidentity/driver"
	mldriver "github.com/stackshy/cloudemu/v2/services/managedlustre/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mongodriver "github.com/stackshy/cloudemu/v2/services/mongocluster/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	syndriver "github.com/stackshy/cloudemu/v2/services/synapse/driver"
	tabledriver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

// Drivers bundles the driver interfaces the Azure server can expose. Leave a
// field nil to omit that service; the server returns 501 Not Implemented for
// any request that no registered handler matches.
//
// VirtualMachines / Disks / Snapshots / Images all delegate to the same
// compute driver: the driver's Volume*/Snapshot*/Image* methods back the
// corresponding resources.
type Drivers struct {
	VirtualMachines computedriver.Compute
	Disks           computedriver.Compute
	Snapshots       computedriver.Compute
	Images          computedriver.Compute
	SSHPublicKeys   computedriver.Compute
	BlobStorage     storagedriver.Bucket
	// QueueStorage serves the Azure Queue Storage data-plane REST API against
	// the messagequeue driver.
	QueueStorage mqdriver.MessageQueue
	// TableStorage serves the Azure Table Storage data-plane REST API against
	// the tablestorage driver.
	TableStorage tabledriver.TableStorage
	CosmosDB     dbdriver.Database
	// ManagedCassandra serves Microsoft.DocumentDB/cassandraClusters (Azure
	// Managed Instance for Apache Cassandra) via the ARM protocol.
	ManagedCassandra mcdriver.ManagedCassandra
	// CosmosPostgreSQL serves Microsoft.DBforPostgreSQL/serverGroupsv2 (Azure
	// Cosmos DB for PostgreSQL, Citus) via the ARM protocol.
	CosmosPostgreSQL cpgdriver.CosmosPostgreSQL
	Network          netdriver.Networking
	Monitor          mondriver.Monitoring
	Functions        sdrv.Serverless
	ServiceBus       servicebus.Backend
	SQL              rdbdriver.RelationalDB
	PostgresFlex     rdbdriver.RelationalDB
	MySQLFlex        rdbdriver.RelationalDB
	AKS              aksserver.Backend
	// ManagedIdentity serves Microsoft.ManagedIdentity/userAssignedIdentities.
	ManagedIdentity midriver.ManagedIdentities
	// LoadTesting serves Microsoft.LoadTestService/loadTests.
	LoadTesting ltdriver.LoadTests
	// SignalR serves Microsoft.SignalRService/signalR.
	SignalR signalrsrv.Store
	// WebPubSub serves Microsoft.SignalRService/webPubSub.
	WebPubSub webpubsubsrv.Store
	// Communication serves Microsoft.Communication/communicationServices.
	Communication communicationsrv.Store
	// DigitalTwins serves Microsoft.DigitalTwins/digitalTwinsInstances.
	DigitalTwins dtdriver.DigitalTwins
	// ManagedGrafana serves Microsoft.Dashboard/grafana.
	ManagedGrafana mgdriver.ManagedGrafana
	// AppInsights, ManagementLocks and ScopeTags are the persisted stores behind
	// the always-on components, locks and tags-at-scope handlers. A nil store
	// gives that handler a private, unpersisted one.
	AppInsights     *aiprov.Mock
	ManagementLocks *lockprov.Mock
	// Insights is the persisted store behind the Azure Monitor ARM resources
	// (alerts, action groups, autoscale, query rules, data collection rules, web
	// tests, solutions) and diagnostic settings. Nil gives a private one.
	Insights  *insightsprov.Mock
	ScopeTags ScopeTagStore
	// PredefinedTags holds the subscription's predefined tag names and values
	// (PUT/DELETE tagNames). Nil gives the handler a private store.
	PredefinedTags *predefinedtags.Mock
	// RPRegistration holds each subscription's resource-provider registration
	// state. Nil gives the providers handler a private store.
	RPRegistration *rpregistration.Mock
	// HandlerState persists the state of the handlers with no driver of their own
	// (Kusto, diagnostic settings, Event Grid system topics and domains, alerts).
	// Nil leaves that state in memory only.
	HandlerState *handlerstate.Mock
	// ARMDeployments holds Microsoft.Resources/deployments records; nil gives the
	// deployments handler a private, unpersisted store.
	ARMDeployments *armdeployprov.Mock
	// DevCenter serves Microsoft.DevCenter/devcenters.
	DevCenter dcdriver.DevCenters
	// Purview serves Microsoft.Purview/accounts.
	Purview purviewsrv.Store
	// ChaosStudio serves Microsoft.Chaos/experiments.
	ChaosStudio chaosstudiosrv.Store
	// ElasticSan serves Microsoft.ElasticSan/elasticSans.
	ElasticSan esandriver.ElasticSans
	// ManagedLustre serves Microsoft.StorageCache/amlFilesystems.
	ManagedLustre mldriver.ManagedLustre
	// AppConfiguration serves Microsoft.AppConfiguration/configurationStores.
	AppConfiguration appconfigsrv.Store
	// RedisEnterprise serves Microsoft.Cache/redisEnterprise plus its nested
	// databases child resource.
	RedisEnterprise redisenterprisesrv.Store
	// HealthcareApis serves Microsoft.HealthcareApis/workspaces plus its nested
	// fhirservices and dicomservices child resources.
	HealthcareApis hcdriver.HealthcareAPIs
	// MongoCluster serves Microsoft.DocumentDB/mongoClusters (Cosmos DB for
	// MongoDB, vCore), plus its listConnectionStrings action.
	MongoCluster mongodriver.MongoClusters
	// Batch serves Microsoft.Batch/batchAccounts plus its nested pools child
	// resource and the account-key / pool-resize actions.
	Batch batchsrv.Store
	// StreamAnalytics serves Microsoft.StreamAnalytics/streamingjobs plus its
	// nested transformation/inputs/outputs/functions child resources and the
	// job start/stop/scale actions.
	StreamAnalytics streamanalyticssrv.Store
	// RecoveryServices serves Microsoft.RecoveryServices/vaults plus its nested
	// backupPolicies collection and the backupconfig / backupstorageconfig
	// singletons.
	RecoveryServices recoveryservicessrv.Store
	// IoTHub serves Microsoft.Devices/IotHubs plus its listkeys /
	// getKeysForKeyName actions and the nested event-hub consumer groups.
	IoTHub iotdriver.IoTHubs
	// APIManagement serves Microsoft.ApiManagement: the service control plane,
	// its soft-deleted services, checkNameAvailability and the child resources
	// around a service's create, refresh and destroy.
	APIManagement apimanagementsrv.Store
	// Logic serves Microsoft.Logic/workflows (Consumption Logic Apps) plus the
	// enable / disable actions.
	Logic logicdriver.Workflows
	// SQLVirtualMachine serves Microsoft.SqlVirtualMachine/sqlVirtualMachines:
	// the SQL-management overlay on a compute VM.
	SQLVirtualMachine sqlvirtualmachinesrv.Store
	// ContainerApps serves Microsoft.App managedEnvironments, containerApps and jobs.
	ContainerApps containerappssrv.Store
	// ARO serves Microsoft.RedHatOpenShift/openShiftClusters (Azure Red Hat
	// OpenShift) on the shared Kubernetes data plane.
	ARO aroserver.Backend
	IAM iamdriver.IAM
	ACR crdriver.ContainerRegistry
	// ContainerInstances serves the Azure Container Instances
	// (Microsoft.ContainerInstance/containerGroups) ARM API against the
	// containerinstances driver.
	ContainerInstances acidriver.ContainerInstances
	// KeyVault serves the Key Vault secrets data-plane API (/secrets/…)
	// against the secrets driver.
	KeyVault secretsdriver.Secrets
	// DNS serves the Azure DNS (Microsoft.Network/dnsZones) ARM API against the
	// dns driver.
	DNS dnsdriver.DNS
	// LB serves the Azure Load Balancer (Microsoft.Network/loadBalancers) ARM
	// API against the loadbalancer driver.
	LB lbdriver.LoadBalancer
	// AppGateway serves the Azure Application Gateway
	// (Microsoft.Network/applicationGateways) ARM API against the
	// applicationgateway driver.
	AppGateway agdriver.AzureApplicationGateways
	// Firewall serves the Azure Firewall (Microsoft.Network/azureFirewalls) and
	// Firewall Policy (Microsoft.Network/firewallPolicies) ARM APIs against the
	// azurefirewall driver.
	Firewall fwdriver.AzureFirewalls
	// Bastion serves the Azure Bastion (Microsoft.Network/bastionHosts) ARM API
	// against the bastion driver.
	Bastion bastiondriver.BastionHosts
	// FrontDoor serves the Azure Front Door Standard/Premium
	// (Microsoft.Cdn/profiles + afdEndpoints + originGroups) ARM API against the
	// frontdoor driver.
	FrontDoor fddriver.AzureFrontDoorProfiles
	// PrivateDNS serves the Azure Private DNS
	// (Microsoft.Network/privateDnsZones) ARM API (private zones,
	// virtualNetworkLinks and record sets) against the privatedns driver.
	PrivateDNS pddriver.PrivateDNS
	// EventGrid serves the Azure Event Grid (Microsoft.EventGrid/topics) ARM API
	// against the eventbus driver, mapping topics to event buses.
	EventGrid ebdriver.EventBus
	// EventHub serves Microsoft.EventHub/namespaces and their event hubs,
	// consumer groups, authorization rules and network rule set.
	EventHub ehdriver.EventHub
	// Synapse serves Microsoft.Synapse/workspaces and their SQL pools, Spark
	// pools and integration runtimes.
	Synapse syndriver.Synapse
	// LogAnalytics serves the Log Analytics
	// (Microsoft.OperationalInsights/workspaces) ARM API against the logging
	// driver. The workspace lifecycle maps onto the driver's log-group
	// lifecycle; the data-plane log-query API is out of scope.
	LogAnalytics logdriver.Logging
	// Cache serves the Azure Cache for Redis (Microsoft.Cache/redis) ARM API
	// against the cache driver's cluster control plane.
	Cache cachedriver.Cache
	// NotificationHubs serves the Microsoft.NotificationHubs ARM API against the
	// notification driver.
	NotificationHubs    notifdriver.Notification
	Databricks          dbxdriver.Databricks
	DatabricksDataPlane dbxdriver.DataPlane
	// DataFactory serves the Microsoft.DataFactory/factories ARM API against the
	// datafactory driver.
	DataFactory       dfdriver.Factories
	CognitiveServices azureaidriver.CognitiveServices
	MachineLearning   azureaidriver.MachineLearning
	AzureAIDataPlane  azureaidriver.DataPlane
	SearchControl     azuresearchdriver.SearchControl
	SearchDataPlane   azuresearchdriver.SearchDataPlane
	// K8sAPI is the shared in-memory Kubernetes data-plane API server. It is
	// shared with awsserver.Drivers.K8sAPI and gcpserver.Drivers.K8sAPI so a
	// kubeconfig issued by any provider's control plane (EKS/AKS/GKE) reaches
	// the same backend. Leave nil to disable Kubernetes data-plane support.
	K8sAPI *kubernetes.APIServer
	// ResourceGroups stores ARM resource groups. Leave nil for a private
	// in-memory store that is not part of any snapshot.
	ResourceGroups resourcegroups.Store
	// PropertyOverlay stores the request properties echoed back although no
	// handler models them. Leave nil for a private in-memory store that is not
	// part of any snapshot.
	PropertyOverlay PropertyStore
	// ResourceDiscovery is the cross-service inventory engine. Required to
	// serve Azure Resource Graph (armresourcegraph) requests. Leave nil to
	// omit the handler. SubscriptionID is needed for the subscription-scoping
	// check on incoming queries.
	ResourceDiscovery *resourcediscovery.Engine
	SubscriptionID    string
	// TenantID is the Azure AD tenant reported by the subscriptions Get/List and
	// the global tenants list. Empty falls back to defaultTenantID.
	TenantID string
	// EnforceAuth turns on Azure claims-based bearer authentication: each
	// incoming request must carry an "Authorization: Bearer <jwt>" whose claims
	// validate (accepted Azure audience, un-expired "exp", a principal claim),
	// and the resolved principal is attached to the request context. Missing,
	// malformed, expired or wrong-audience tokens are rejected with 401
	// InvalidAuthenticationToken. Off by default, which accepts any credentials
	// exactly as before.
	//
	// Because cloudemu does not hold Azure AD's signing key, the token SIGNATURE
	// is NOT verified; only its structure and claims are. This is a documented
	// limitation, distinct from AWS SigV4 where the shared secret lets the
	// emulator verify signatures. This gate is authentication only; RBAC
	// authorization is a follow-up.
	EnforceAuth bool
	// Clock is the provider's clock: the api-version date check and async
	// operation times follow it. Nil uses the default clock of
	// config.NewOptions.
	Clock config.Clock
	// Tokens mints the token endpoint's access tokens and checks bearer tokens
	// under EnforceAuth, on the provider's clock. Leave nil to omit the token
	// endpoint; EnforceAuth then panics.
	Tokens iamdriver.AzureTokens
}

// defaultTenantID is reported when Drivers.TenantID is unset, so a caller
// verifying an account always sees a well-formed tenant GUID.
const defaultTenantID = "11111111-1111-1111-1111-111111111111"

// ScopeTagStore is the tags-at-scope store as the server uses it: the tags
// handler's reads and writes, plus the move and delete cascades. The
// provider's *tagsatscope.API satisfies it.
type ScopeTagStore interface {
	tagssrv.Store
	MoveTree(mv scope.Move)
	EvictTree(id string)
}

// New returns a server that speaks the Azure ARM JSON wire protocol for every
// non-nil driver in d. Routing is path-based on
//
//	/subscriptions/{sub}/resourceGroups/{rg}/providers/{provider}/{type}/...
//
// so handlers can be listed independently; virtualMachines doesn't conflict
// with future blob storage or networking handlers.
//
// New returns an http.Handler speaking the Azure ARM JSON wire protocol for
// every non-nil driver in d. The assembled server is wrapped so unmodeled
// request properties survive into responses (see echoUnmodeledProperties)
// rather than being silently dropped.
//
//nolint:gocritic // Drivers is all interface fields, passed by value.
func New(d Drivers) http.Handler {
	return assemble(d)
}

// assemble builds the handler New returns. A nil d.Clock (hand-built Drivers)
// becomes the default clock here, the only default; every gate and handler
// takes d.Clock.
//
//nolint:gocritic // Drivers is all interface fields, passed by value.
func assemble(d Drivers) http.Handler {
	if d.Clock == nil {
		d.Clock = config.NewOptions().Clock
	}

	// A store that stamps times takes the clock, so its private default is
	// built here rather than in the handler.
	if d.AppInsights == nil {
		d.AppInsights = aiprov.New(d.Clock)
	}

	hs, wired := handlers(d)
	providersHandler, rgHandler, locksHandler := wired.providers, wired.rg, wired.locks
	tagsHandler, deploymentsHandler, iamHandler := wired.tags, wired.deployments, wired.iam
	routed, scopeTags := wired.routed, wired.scopeTags

	// Pre-dispatch chokepoint. Two hooks share the single slot, composed so both
	// run before handler matching (and before the unmodeled-property overlay
	// wraps the response):
	//   - Opt-in claims-based bearer authentication (nil unless EnforceAuth), so
	//     the default request path is byte-for-byte unchanged when it is off.
	//   - Always-on management-lock enforcement, matching real Azure which has no
	//     enforce toggle. It is inert until a caller creates a lock.
	// Auth runs first for fidelity (authenticate, then evaluate locks); since
	// neither mutates the body the order is behaviorally irrelevant.
	srv := server.MustNew(server.Gates{Cloud: "azure"}, hs...)

	var authGate preDispatch

	if d.EnforceAuth {
		if d.Tokens == nil {
			panic("azure: EnforceAuth needs Drivers.Tokens to verify bearer tokens")
		}

		authGate = newAuthGate(d.Tokens)
	}

	srv.SetNotImplemented(func(w http.ResponseWriter, r *http.Request) {
		azurearm.WriteError(w, http.StatusNotImplemented, "NotImplemented",
			"cloudemu does not implement "+r.Method+" "+r.URL.Path+".")
	})
	srv.SetPreDispatch(composePreDispatch(authGate, newAPIVersionGate(d.Clock),
		newRegistrationGate(providersHandler), newResourceGroupGate(rgHandler),
		newLockGate(locksHandler)))

	// When the monitoring backend can record Activity Log events, observe every
	// served ARM request and log a management event so the Activity Log API
	// reflects real API activity. This is the Azure analog of the AWS
	// CloudTrail observer.
	if rec, ok := d.Monitor.(mondriver.ActivityLogRecorder); ok {
		srv.SetObserver(func(r *http.Request) { recordActivityLogEvent(rec, r) })
	}

	rgHandler.SetPurgers(resourcegroups.SortPurgers(wired.purgers))
	rgHandler.SetMovers(wired.movers)
	rgHandler.SetLockChecker(locksHandler)

	ops := newAsyncOps(srv, d.Clock)
	persistHandlerState(d.HandlerState, "azure/asyncops", ops)

	overlay := newPropertyOverlay(d.PropertyOverlay)

	// A moved resource takes what the server keeps by its id along: its
	// unmodeled properties, its management locks and its scope tags.
	rgHandler.SetMoveObserver(func(mv scope.Move) {
		overlay.moveTree(mv)
		scopeTags.MoveTree(mv)

		for _, k := range wired.rekeyers {
			k.MoveTree(mv)
		}
	})

	router := echoUnmodeledProperties(ops, overlay,
		append([]treeEvicter{scopeTags}, wired.evicters...), wired.observers)

	// The Tags API reads and writes resource and resource-group tags on the
	// resource itself, through the full router so locks and overlays apply.
	tagsHandler.SetRouter(router)
	deploymentsHandler.SetRouter(router)
	deploymentsHandler.SetRegistrar(providersHandler.Register)
	deploymentsHandler.SetLockCheck(func(id string) bool {
		_, _, blocked := locksHandler.Enforce(id, http.MethodDelete)
		return blocked
	})

	// Role assignments confirm their scope resource exists by reading it through
	// the same router, so every resource type the server serves is covered.
	if iamHandler != nil {
		iamHandler.SetRouter(router)
	}

	for _, h := range routed {
		h.SetRouter(router)
	}

	return router
}

// wiring holds the handlers New connects to the dispatcher, the router and
// each other once the handler list is complete.
type wiring struct {
	providers   *providerssrv.Handler
	rg          *resourcegroups.Handler
	locks       *locks.Handler
	tags        *tagssrv.Handler
	deployments *deploymentssrv.Handler
	iam         *iam.Handler
	routed      []interface{ SetRouter(router http.Handler) }
	scopeTags   ScopeTagStore
	hooks
}

// hooks holds the handlers that join a cross-handler hook. Each joins by name
// where it is built, so nothing searches the handler list for them;
// TestEveryHookHandlerIsWired fails for a handler that implements a hook and
// did not join it.
type hooks struct {
	purgers   []resourcegroups.ResourceGroupPurger
	movers    []resourcegroups.ResourceMover
	rekeyers  []resourcegroups.IDRekeyer
	evicters  []treeEvicter
	observers []resourceWriteObserver
}

// purging adds h to the resource-group cascade and returns it for the
// handler list.
func (k *hooks) purging(h interface {
	server.Handler
	resourcegroups.ResourceGroupPurger
},
) server.Handler {
	k.purgers = append(k.purgers, h)

	return h
}

// handlers returns the Azure handlers for every non-nil driver in d, in
// dispatch order, and the ones New wires after building the dispatcher.
//
//nolint:gocritic,gocyclo,gocognit,funlen // Drivers is all interface fields; one if-per-driver is the simplest expression
func handlers(d Drivers) ([]server.Handler, wiring) {
	var (
		hs     []server.Handler
		joined hooks
	)

	// Management locks are constructed once and shared: the same instance is
	// registered as the CRUD handler and handed to the enforcement gate below,
	// so the gate reads the exact store callers write to.
	locksHandler := locks.New(d.ManagementLocks)

	tenantID := d.TenantID
	if tenantID == "" {
		tenantID = defaultTenantID
	}

	// The subscriptions endpoints (list / get / locations) have no driver: the
	// emulator serves a single estate under one subscription and echoes it back.
	hs = append(hs, subscriptions.New(d.SubscriptionID, tenantID))

	// The global tenants list is a non-/subscriptions ARM path; register it
	// before the permissive blob fallback so it isn't swallowed as a blob call.
	hs = append(hs, tenants.New(tenantID))

	// Resource-provider registration (Microsoft.Resources "providers" surface):
	// the bare /subscriptions/{sub}/providers list, a single-namespace get, and
	// the register / unregister actions CLIs and IaC tools call at startup. The
	// registration state persists in providers/azure/rpregistration. Registered
	// early so its strict path match wins; its Matches never claims the deeper
	// /providers/{namespace}/{resourceType}/... paths owned by the service
	// handlers, so it does not shadow them.
	providersHandler := providerssrv.New(d.RPRegistration)
	hs = append(hs, providersHandler)

	// AAD bootstrap endpoints so an unmodified Terraform azurerm provider (and
	// other SDKs resolving a custom cloud via ARM_METADATA_HOSTNAME) can discover
	// the ARM + login endpoints and obtain a bearer token before any ARM call.
	// Both live outside /subscriptions/: an exact /metadata/endpoints match and a
	// /{tenant}/oauth2/...token suffix match, disjoint from every ARM and blob
	// data-plane path. So they are registered here, ahead of the permissive blob
	// fallback, and shadow nothing.
	hs = append(hs, aad.NewMetadata())
	if d.Tokens != nil {
		hs = append(hs, aad.NewToken(tenantID, d.Tokens))
	}
	// OpenID Connect discovery (/{tenant}/[v2.0/].well-known/openid-configuration)
	// and its keys: MSAL, and so `az login`, fetches the document to find the
	// token endpoint above. Its paths are disjoint from ARM and from path-style
	// blob URLs (see OpenIDHandler.Matches).
	hs = append(hs, aad.NewOpenID())
	// The device code, authorize and logout endpoints the documents name answer
	// an Entra-style JSON error (the emulator supports only client credentials).
	hs = append(hs, aad.NewUnsupportedFlow())

	// Management locks (Microsoft.Authorization/locks) attach at any scope,
	// including a nested .../providers/{ns}/{type}/{name}/providers/Microsoft.
	// Authorization/locks/{lock} on an individual resource. A resource-scope lock
	// URL's leading /providers/{ns}/{type} pair is claimed by that resource type's
	// own handler (whose azurearm.ParsePath match ignores the trailing locks
	// segment), so the locks handler must register BEFORE the per-resource-type
	// handlers to win first-match dispatch. Its Matches is a scope-agnostic
	// substring test on /providers/microsoft.authorization/locks, a path no
	// resource handler produces, so registering it early shadows nothing. Locks
	// are a pure management-plane concept with no backing driver, so the handler
	// is always registered (like subscriptions/tenants). This same instance
	// backs the always-on enforcement gate wired via SetPreDispatch below.
	hs = append(hs, locksHandler)
	joined.rekeyers = append(joined.rekeyers, locksHandler)

	// IAM matches /providers/Microsoft.Authorization/role{Definitions,Assignments}
	// and denyAssignments at any scope, including the extension form under an
	// individual resource (.../virtualNetworks/vn/providers/Microsoft.
	// Authorization/roleAssignments/{id}). Like locks it must register before
	// every per-resource-type handler, whose ParsePath match would otherwise
	// claim the leading /providers/{ns}/{type} pair and apply the write to the
	// parent resource. Its Matches is a substring test no resource handler
	// produces, so registering it early shadows nothing.
	//
	// The Drivers.IAM field stays typed as the shared iamdriver.IAM (rather
	// than iam.Driver) so the docs/coverage generator's registration check
	// (which recognizes only services/<name>/driver package types) still
	// links this field to the "iam" service. The handler additionally needs
	// the Azure-only RoleAssignment surface (see iam.Driver): every real
	// driver behind this field is *azureiam.Mock (providers/azure/iam),
	// which implements it, so the assertion below always succeeds in
	// practice; it fails fast at server construction, not at request time,
	// if a future caller ever wires in some other iamdriver.IAM.
	var iamHandler *iam.Handler

	// Handlers that read other resources through the router: Azure Monitor (a
	// diagnostic setting's target and destinations, a metric's resource region)
	// and Event Grid (an extension subscription's scope, a system topic source).
	var routed []interface{ SetRouter(router http.Handler) }

	if d.IAM != nil {
		drv, ok := d.IAM.(iam.Driver)
		if !ok {
			panic(fmt.Sprintf("azure: Drivers.IAM (%T) does not implement iam.Driver (role assignments)", d.IAM))
		}

		iamHandler = iam.New(drv)
		hs = append(hs, joined.purging(iamHandler))
		joined.rekeyers = append(joined.rekeyers, iamHandler)
	}

	// Build the per-service handlers that own resource-group-scoped resources up
	// front; they are registered at their normal positions further below. A
	// resource group is a pure container, so deleting it must delete the
	// resources created under it. Each handler that owns such resources joins
	// that cascade as it is listed (joined.purging), and New orders them by
	// their PurgePhase.
	var (
		vnetHandler      *vnet.Handler
		vmHandler        *virtualmachines.Handler
		storageHandler   *storageaccountsrv.Handler
		lbHandler        *lbsrv.Handler
		appGwHandler     *appgatewaysrv.Handler
		firewallHandler  *azurefirewallsrv.Handler
		bastionHandler   *bastionsrv.Handler
		frontDoorHandler *frontdoorsrv.Handler
		privateDNS       *privatednssrv.Handler
	)

	// Virtual machines are purged before the networking resources they consume
	// (NICs, subnets), via PhaseCompute: tearing a VM down first clears its NICs'
	// virtualMachine back-reference, so the vnet purger's NIC delete is not
	// blocked by the attached-NIC guard.
	if d.VirtualMachines != nil {
		vmHandler = virtualmachines.New(d.VirtualMachines, d.Network)
		// A disk encryption set's activeKey is validated against Key Vault.
		vmHandler.SetKeyVault(d.KeyVault)
	}

	if d.Network != nil {
		vnetHandler = vnet.New(d.Network)

		if vmHandler != nil {
			vnetHandler.SetVMPowerResolver(vmHandler.PowerState)
		}
	}

	if d.LB != nil {
		lbHandler = lbsrv.New(d.LB)

		if vnetHandler != nil {
			if az, ok := d.LB.(lbdriver.AzureLoadBalancers); ok {
				vnetHandler.SetLBResolver(az)
			}
		}

		// Project a backend address pool's read-only backendIPConfigurations from
		// the NIC side of the association, so NIC↔LB pool membership reflects on
		// both sides. Only wired when the networking driver exposes NICs.
		if nics, ok := d.Network.(netdriver.AzureNetworkInterfaces); ok {
			lbHandler.SetNICResolver(nics)
		}

	}

	// Application Gateway is a resource-group-scoped Microsoft.Network resource,
	// so its handler joins the purge cascade. Registered further below.
	if d.AppGateway != nil {
		appGwHandler = appgatewaysrv.New(d.AppGateway)
	}

	// Azure Firewall + Firewall Policy are resource-group-scoped
	// Microsoft.Network resources, so their handler joins the purge cascade.
	// Registered further below.
	if d.Firewall != nil {
		firewallHandler = azurefirewallsrv.New(d.Firewall)
	}

	// Azure Bastion is a resource-group-scoped Microsoft.Network resource, so its
	// handler joins the purge cascade. Registered further below.
	if d.Bastion != nil {
		bastionHandler = bastionsrv.New(d.Bastion)
	}

	// Azure Front Door (Microsoft.Cdn/profiles) is a resource-group-scoped
	// resource whose delete cascades its afdEndpoints and originGroups, so its
	// handler joins the purge cascade. Registered further below.
	if d.FrontDoor != nil {
		frontDoorHandler = frontdoorsrv.New(d.FrontDoor)
	}

	// Private DNS zones (and their vnet links and records) are resource-group-
	// scoped Microsoft.Network resources, so their handler joins the purge
	// cascade. Registered further below.
	if d.PrivateDNS != nil {
		privateDNS = privatednssrv.New(d.PrivateDNS)

		if vnetHandler != nil {
			vnetHandler.SetPrivateDNS(d.PrivateDNS)
		}

		if vnetHandler != nil {
			privateDNS.SetVNetResolver(vnetHandler.VNetExists)
		}
	}

	if d.BlobStorage != nil {
		// ARM queues and tables share the data-plane stores, so either surface
		// sees what the other created.
		storageHandler = storageaccountsrv.New(d.BlobStorage).WithQueues(d.QueueStorage).WithTables(d.TableStorage)
	}

	// User-assigned managed identities: a resource-group-scoped resource, so its
	// handler joins the purge cascade. Registered further below.
	var managedIdentityHandler *managedidentitysrv.Handler
	if d.ManagedIdentity != nil {
		managedIdentityHandler = managedidentitysrv.New(d.ManagedIdentity)
	}

	// Load tests: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Registered further below.
	var loadTestingHandler *loadtestingsrv.Handler
	if d.LoadTesting != nil {
		loadTestingHandler = loadtestingsrv.New(d.LoadTesting)
	}

	// SignalR: a resource-group-scoped resource, so its handler joins the purge
	// cascade. Registered further below.
	var signalRHandler *signalrsrv.Handler
	if d.SignalR != nil {
		signalRHandler = signalrsrv.New(d.SignalR)
	}

	// Web PubSub: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Registered further below.
	var webPubSubHandler *webpubsubsrv.Handler
	if d.WebPubSub != nil {
		webPubSubHandler = webpubsubsrv.New(d.WebPubSub)
	}

	// Communication Services: a resource-group-scoped resource, so its handler
	// joins the purge cascade. Registered further below.
	var communicationHandler *communicationsrv.Handler
	if d.Communication != nil {
		communicationHandler = communicationsrv.New(d.Communication)
	}

	// Digital Twins: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Registered further below.
	var digitalTwinsHandler *digitaltwinssrv.Handler
	if d.DigitalTwins != nil {
		digitalTwinsHandler = digitaltwinssrv.New(d.DigitalTwins)
	}

	// Managed Grafana: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Registered further below.
	var managedGrafanaHandler *managedgrafanasrv.Handler
	if d.ManagedGrafana != nil {
		managedGrafanaHandler = managedgrafanasrv.New(d.ManagedGrafana)
	}

	// Dev Center: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Registered further below.
	var devCenterHandler *devcentersrv.Handler
	if d.DevCenter != nil {
		devCenterHandler = devcentersrv.New(d.DevCenter)
	}

	// Purview: a resource-group-scoped resource, so its handler joins the purge
	// cascade. Registered further below.
	var purviewHandler *purviewsrv.Handler
	if d.Purview != nil {
		purviewHandler = purviewsrv.New(d.Purview)
	}

	// Chaos Studio: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Registered further below.
	var chaosStudioHandler *chaosstudiosrv.Handler
	if d.ChaosStudio != nil {
		chaosStudioHandler = chaosstudiosrv.New(d.ChaosStudio)
	}

	// Elastic SAN: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Registered further below.
	var elasticSanHandler *elasticsansrv.Handler
	if d.ElasticSan != nil {
		elasticSanHandler = elasticsansrv.New(d.ElasticSan)
	}

	// Managed Lustre: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Registered further below.
	var managedLustreHandler *managedlustresrv.Handler
	if d.ManagedLustre != nil {
		managedLustreHandler = managedlustresrv.New(d.ManagedLustre)
	}

	// App Configuration: a resource-group-scoped resource, so its handler joins
	// the purge cascade. Registered further below.
	var appConfigHandler *appconfigsrv.Handler
	if d.AppConfiguration != nil {
		appConfigHandler = appconfigsrv.New(d.AppConfiguration)
	}

	// Redis Enterprise: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Deleting the group tears down every cluster and its databases.
	// Registered further below.
	var redisEnterpriseHandler *redisenterprisesrv.Handler
	if d.RedisEnterprise != nil {
		redisEnterpriseHandler = redisenterprisesrv.New(d.RedisEnterprise)
	}

	// Health Data Services: a resource-group-scoped resource, so its handler joins
	// the purge cascade. Deleting the group tears down every workspace and its
	// FHIR/DICOM services. Registered further below.
	var healthcareApisHandler *healthcareapissrv.Handler
	if d.HealthcareApis != nil {
		healthcareApisHandler = healthcareapissrv.New(d.HealthcareApis)
	}

	// Mongo clusters: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Deleting the group tears down every mongo cluster.
	// Registered further below.
	var mongoClusterHandler *mongoclustersrv.Handler
	if d.MongoCluster != nil {
		mongoClusterHandler = mongoclustersrv.New(d.MongoCluster)
	}

	// Batch: a resource-group-scoped resource, so its handler joins the purge
	// cascade. Deleting the group tears down every account and its pools.
	// Registered further below.
	var batchHandler *batchsrv.Handler
	if d.Batch != nil {
		batchHandler = batchsrv.New(d.Batch)
	}

	// Stream Analytics: a resource-group-scoped resource, so its handler joins
	// the purge cascade. Deleting the group tears down every job and its
	// transformation/inputs/outputs/functions. Registered further below.
	var streamAnalyticsHandler *streamanalyticssrv.Handler
	if d.StreamAnalytics != nil {
		streamAnalyticsHandler = streamanalyticssrv.New(d.StreamAnalytics)
	}

	// Recovery Services: a resource-group-scoped resource, so its handler joins
	// the purge cascade. Deleting the group tears down every vault and its backup
	// policies / configs. Registered further below.
	var recoveryServicesHandler *recoveryservicessrv.Handler
	if d.RecoveryServices != nil {
		recoveryServicesHandler = recoveryservicessrv.New(d.RecoveryServices)
	}

	// IoT Hub: a resource-group-scoped resource, so its handler joins the purge
	// cascade. Deleting the group tears down every hub and its consumer groups.
	// Registered further below.
	var iotHubHandler *iothubsrv.Handler
	if d.IoTHub != nil {
		iotHubHandler = iothubsrv.New(d.IoTHub)
	}

	// API Management: a resource-group-scoped resource, so its handler joins the
	// purge cascade. Deleting the group tears down every API Management service.
	// Registered further below.
	var apiManagementHandler *apimanagementsrv.Handler
	if d.APIManagement != nil {
		apiManagementHandler = apimanagementsrv.New(d.APIManagement)
	}

	// Logic Apps workflows: a resource-group-scoped resource, so its handler joins
	// the purge cascade. Deleting the group tears down every workflow. Registered
	// further below.
	var logicHandler *logicsrv.Handler
	if d.Logic != nil {
		logicHandler = logicsrv.New(d.Logic)
	}

	// SQL virtual machines: a resource-group-scoped resource, so its handler
	// joins the purge cascade. Deleting the group tears down the SQL-management
	// overlay records but never the paired compute VMs. Registered further below.
	var sqlVMHandler *sqlvirtualmachinesrv.Handler
	if d.SQLVirtualMachine != nil {
		sqlVMHandler = sqlvirtualmachinesrv.New(d.SQLVirtualMachine)
	}

	// Container Apps (managed environments + container apps): resource-group-scoped
	// resources, so their handler joins the purge cascade. Registered further below.
	var containerAppsHandler *containerappssrv.Handler
	if d.ContainerApps != nil {
		containerAppsHandler = containerappssrv.New(d.ContainerApps)
	}

	// Application Insights components (Microsoft.Insights/components) are
	// resource-group-scoped, so the (always-on, driverless) handler joins the
	// purge cascade. Registered further below.
	appInsightsHandler := appinsightssrv.New(d.AppInsights)

	// Data Factory (Microsoft.DataFactory/factories) is a resource-group-scoped
	// resource, so its handler joins the purge cascade. Registered further below.
	var dataFactoryHandler *datafactorysrv.Handler
	if d.DataFactory != nil {
		dataFactoryHandler = datafactorysrv.New(d.DataFactory)
	}

	// Resource groups have no driver of their own: they are containers, and the
	// emulator tracks membership by the ids resources already carry. The
	// discovery engine (nil-safe) lets exportTemplate enumerate that membership;
	// the purgers (complete once every handler is listed) cascade a group
	// delete into its resources.
	rgHandler := resourcegroups.NewWithStore(d.ResourceGroups, d.ResourceDiscovery)
	persistHandlerState(d.HandlerState, "azure/resourcegroup-operations", rgHandler)
	hs = append(hs, rgHandler)

	// Tags resource provider (Microsoft.Resources/tags/default). Resource-group
	// and resource scopes read and write the resource's own tags through the
	// router (wired at the end); the store keeps subscription tag sets. Its path suffix
	// /providers/Microsoft.Resources/tags/default is disjoint from the
	// resource-group paths above and the Microsoft.ResourceGraph/generic-resources
	// listings, so registration order is unconstrained.
	scopeTags := d.ScopeTags
	if scopeTags == nil {
		scopeTags = tagsatscope.New()
	}

	tagsHandler := tagssrv.New(scopeTags)
	hs = append(hs, joined.purging(tagsHandler))

	// ARM deployments (Microsoft.Resources/deployments) at resource-group and subscription scope.
	// The path is disjoint from every other handler's; deployed resources are
	// created through the router (wired at the end), and the handler joins the
	// purge cascade so a group delete drops its deployment history.
	deploymentsHandler := deploymentssrv.New(d.ARMDeployments, tenantID)
	hs = append(hs, joined.purging(deploymentsHandler))

	// microsoft.insights extension resources (metrics, metricDefinitions,
	// diagnosticSettings) hang off an arbitrary resource URI, so they must claim
	// those paths before the underlying resource's own handler. Registered first.
	if d.Monitor != nil {
		metricsHandler := monitor.NewMetricsHandler(d.Monitor)
		hs = append(hs, metricsHandler)

		diagSettings := monitor.NewDiagnosticSettingsHandler(d.Insights)
		hs = append(hs, joined.purging(diagSettings))
		joined.rekeyers = append(joined.rekeyers, diagSettings)

		routed = append(routed, metricsHandler, diagSettings)
		// Activity Log read API, registered only when the monitoring backend
		// supports the recorder capability, so its suffix match wins over any
		// resource handler for .../eventtypes/management/values.
		if alh := monitor.NewActivityLogHandler(d.Monitor); alh != nil {
			hs = append(hs, alh)
		}
	}

	// Register more-specific compute resource handlers first so their
	// resourceType match wins over virtualMachines (which also accepts the
	// locations sub-path used for async-operation polling).
	if d.Disks != nil {
		hs = append(hs, disks.New(d.Disks))
	}

	if d.Snapshots != nil {
		hs = append(hs, snapshots.New(d.Snapshots))
	}

	if d.Images != nil {
		hs = append(hs, images.New(d.Images))
	}

	if d.SSHPublicKeys != nil {
		hs = append(hs, sshpublickeys.New(d.SSHPublicKeys))
	}

	// Cosmos DB matches on /dbs/* paths; register before the catch-all
	// blob handler.
	if d.CosmosDB != nil {
		cosmosDataPlane := cosmosdb.New(d.CosmosDB)
		hs = append(hs, cosmosDataPlane)
		// Cosmos SQL-API ARM control plane (sqlDatabases / containers /
		// throughputSettings). Shares cosmosDataPlane's state so a control-plane
		// database/container/throughput is visible on the data plane and vice
		// versa. Registered BEFORE cosmosaccount so it wins the first-match over
		// the shared databaseAccounts path for the /sqlDatabases sub-tree; the
		// account handler still serves the account-level path and its actions.
		hs = append(hs, cosmosdb.NewARM(cosmosDataPlane))
		// Cosmos Mongo-API ARM control plane (mongodbDatabases / collections /
		// throughputSettings). Shares cosmosDataPlane's state like the SQL plane;
		// its mongodbDatabases sub-tree is disjoint from sqlDatabases, so order
		// relative to the SQL handler is unconstrained. Registered before
		// cosmosaccount so it wins the first-match over the shared databaseAccounts
		// path for the /mongodbDatabases sub-tree.
		hs = append(hs, cosmosdb.NewMongoARM(cosmosDataPlane))
		// Cosmos-account ARM control plane (Microsoft.DocumentDB/databaseAccounts).
		// Claims only the /providers/Microsoft.DocumentDB/databaseAccounts/
		// management path, disjoint from the /dbs data plane above and from
		// managedcassandra (cassandraClusters), so order is unconstrained. Account
		// DELETE is delegated to the data-plane handler so the account is torn
		// down fully (tables, attributes and data-plane bookkeeping).
		hs = append(hs, joined.purging(cosmosaccount.New(d.CosmosDB, cosmosDataPlane)))
	}

	// Managed Cassandra matches ARM Microsoft.DocumentDB/cassandraClusters paths
	// (disjoint from every other Azure handler).
	if d.ManagedCassandra != nil {
		hs = append(hs, joined.purging(managedcassandra.New(d.ManagedCassandra)))
	}

	if d.CosmosPostgreSQL != nil {
		hs = append(hs, joined.purging(cosmospostgresql.New(d.CosmosPostgreSQL)))
	}

	if vnetHandler != nil {
		hs = append(hs, joined.purging(vnetHandler))
	}

	// Azure DNS shares the Microsoft.Network ARM provider with the network
	// handler above, but claims a disjoint resource type (dnsZones vs
	// virtualNetworks / networkSecurityGroups / locations), so registration
	// order relative to it is unconstrained. Registered before the BlobStorage
	// fallback.
	if d.DNS != nil {
		hs = append(hs, joined.purging(dnssrv.New(d.DNS)))
	}

	// Azure Load Balancer shares the Microsoft.Network ARM provider with the
	// network handler above and the DNS handler, but claims a disjoint resource
	// type (loadBalancers vs virtualNetworks / networkSecurityGroups /
	// locations / dnsZones), so registration order relative to them is
	// unconstrained. Registered before the BlobStorage fallback.
	if lbHandler != nil {
		hs = append(hs, joined.purging(lbHandler))
	}

	// Application Gateway shares the Microsoft.Network ARM provider with the
	// network / DNS / load-balancer handlers above but claims a disjoint resource
	// type (applicationGateways), so registration order relative to them is
	// unconstrained. Registered before the BlobStorage fallback.
	if appGwHandler != nil {
		hs = append(hs, joined.purging(appGwHandler))
	}

	// Azure Firewall shares the Microsoft.Network ARM provider with the network /
	// DNS / load-balancer / app-gateway handlers above but claims two disjoint
	// resource types (azureFirewalls, firewallPolicies), so registration order
	// relative to them is unconstrained. Registered before the BlobStorage
	// fallback.
	if firewallHandler != nil {
		hs = append(hs, joined.purging(firewallHandler))
	}

	// Azure Bastion shares the Microsoft.Network ARM provider with the network /
	// DNS / load-balancer / app-gateway / firewall handlers above but claims a
	// disjoint resource type (bastionHosts), so registration order relative to
	// them is unconstrained. Registered before the BlobStorage fallback.
	if bastionHandler != nil {
		hs = append(hs, joined.purging(bastionHandler))
	}

	// Azure Front Door claims the new Microsoft.Cdn ARM provider namespace,
	// disjoint from every existing handler, so registration order is
	// unconstrained. Registered before the BlobStorage fallback.
	if frontDoorHandler != nil {
		hs = append(hs, joined.purging(frontDoorHandler))
	}

	// Private DNS claims Microsoft.Network/privateDnsZones, disjoint from the
	// public DNS handler's dnsZones even case-insensitively, and from every other
	// Microsoft.Network handler, so registration order relative to them is
	// unconstrained. Registered before the BlobStorage fallback.
	if privateDNS != nil {
		hs = append(hs, joined.purging(privateDNS))
	}

	// Event Grid claims Microsoft.EventGrid/topics: a distinct ARM provider
	// name from every other Azure handler, so registration order is
	// unconstrained. Registered before the BlobStorage fallback.
	if d.EventGrid != nil {
		egHandler := eventgridsrv.New(d.EventGrid)
		persistHandlerState(d.HandlerState, "azure/eventgrid", egHandler)
		hs = append(hs, joined.purging(egHandler))
		routed = append(routed, egHandler)
		joined.rekeyers = append(joined.rekeyers, egHandler)
		joined.evicters = append(joined.evicters, egHandler)
		joined.observers = append(joined.observers, egHandler)
		// Data-plane publish endpoint (POST /api/events, topic taken from the
		// request Host). Registered before the BlobStorage fallback.
		publish := eventgridsrv.NewPublishHandler(d.EventGrid)
		publish.SetKeySource(egHandler)
		hs = append(hs, publish)
		// Namespace (v2) data plane: publish to a namespace topic and pull from
		// its queue subscriptions, addressed by the namespace host.
		if nsData := eventgridsrv.NewNamespaceDataPlaneHandler(d.EventGrid); nsData != nil {
			hs = append(hs, nsData)
		}
	}

	// Log Analytics matches on Microsoft.OperationalInsights/workspaces: a
	// distinct ARM provider name from every other Azure handler, so registration
	// order is unconstrained. Registered before the BlobStorage fallback.
	if d.LogAnalytics != nil {
		hs = append(hs, joined.purging(loganalyticssrv.New(d.LogAnalytics)))
	}

	// Azure Cache for Redis matches on the Microsoft.Cache ARM provider: a
	// unique provider name among Azure handlers, so registration order is
	// unconstrained. Registered before the BlobStorage fallback.
	if d.Cache != nil {
		hs = append(hs, joined.purging(cachesrv.New(d.Cache)))
	}

	// Notification Hubs matches on the Microsoft.NotificationHubs provider: a
	// distinct ARM provider name from every other Azure handler, so
	// registration order is unconstrained. Registered before the BlobStorage
	// fallback.
	if d.NotificationHubs != nil {
		hs = append(hs, joined.purging(notificationhubssrv.New(d.NotificationHubs)))
		// Data-plane device registration API on
		// {namespace}.servicebus.windows.net. Registered before the BlobStorage
		// fallback.
		hs = append(hs, notificationhubssrv.NewRegistrationHandler(d.NotificationHubs))
	}

	if d.Monitor != nil {
		monitorHandler := monitor.New(d.Monitor, d.Insights)
		hs = append(hs, joined.purging(monitorHandler))

		routed = append(routed, monitorHandler)
	}

	if d.Functions != nil {
		hs = append(hs, joined.purging(functions.New(d.Functions)))
	}

	if d.ServiceBus != nil {
		hs = append(hs, joined.purging(servicebus.New(d.ServiceBus)))
	}

	// Event Hubs claims Microsoft.EventHub, which no other handler serves, so
	// its registration order does not matter.
	if d.EventHub != nil {
		hs = append(hs, joined.purging(eventhubsrv.New(d.EventHub)))
	}

	// Kusto (Azure Data Explorer) claims Microsoft.Kusto/clusters (and their
	// databases): a distinct ARM provider name from every other Azure handler,
	// so registration order is unconstrained. It is a self-contained control-plane
	// handler with no backing driver (its state is cluster-scoped ARM containers),
	// so it is always registered.
	kustoHandler := kustosrv.New()
	persistHandlerState(d.HandlerState, "azure/kusto", kustoHandler)
	hs = append(hs, joined.purging(kustoHandler))

	// Kusto query data plane serves the globally-unique /v1|v2/rest/{mgmt,query}
	// paths clients POST to the cluster host. The paths collide with no other
	// handler, so registration order is unconstrained; like the control plane it
	// is driverless, holding the ingested tables in memory. This increment serves
	// the control commands (.create/.show/.drop table); the KQL query evaluator
	// arrives in a later increment.
	hs = append(hs, kustosrv.NewDataPlane())

	// Synapse claims Microsoft.Synapse, which no other handler serves, so its
	// registration order does not matter.
	if d.Synapse != nil {
		hs = append(hs, joined.purging(synapsesrv.New(d.Synapse)))
	}

	// Application Insights components share the microsoft.insights ARM provider
	// with the Azure Monitor handler above but claim the disjoint "components"
	// resource type, so registration order relative to it is unconstrained.
	// Driverless and always registered; must precede the BlobStorage fallback so
	// a components request is not swallowed as a blob call. Created above and
	// joined to the resource-group purge cascade.
	hs = append(hs, joined.purging(appInsightsHandler))

	// Microsoft.Sql provider: distinct ARM provider name from compute and
	// network so registration order is unconstrained.
	if d.SQL != nil {
		hs = append(hs, joined.purging(sql.New(d.SQL)))
	}

	// Postgres Flex matches on a distinct provider name
	// (Microsoft.DBforPostgreSQL) so registration order is unconstrained.
	if d.PostgresFlex != nil {
		hs = append(hs, joined.purging(postgresflex.New(d.PostgresFlex)))
	}

	// MySQL Flex matches on Microsoft.DBforMySQL provider: distinct from
	// Postgres Flex and SQL, so registration order is unconstrained.
	if d.MySQLFlex != nil {
		hs = append(hs, joined.purging(mysqlflex.New(d.MySQLFlex)))
	}

	// AKS matches on Microsoft.ContainerService provider: distinct ARM
	// provider name from compute / network / database, so registration order
	// is unconstrained.
	if d.AKS != nil {
		hs = append(hs, joined.purging(aksserver.New(d.AKS)))
	}

	// ARO matches on Microsoft.RedHatOpenShift: a distinct ARM provider, so
	// registration order relative to AKS/compute/etc. is unconstrained.
	if d.ARO != nil {
		hs = append(hs, joined.purging(aroserver.New(d.ARO)))
	}

	// Databricks matches on Microsoft.Databricks/workspaces: a distinct ARM
	// provider name, so registration order is unconstrained.
	if d.Databricks != nil {
		hs = append(hs, joined.purging(databricks.New(d.Databricks)))
	}

	hs = append(hs, databricksDataPlane(&d)...)

	// Data Factory matches on Microsoft.DataFactory/factories: a distinct ARM
	// provider namespace, so registration order is unconstrained. Must precede the
	// BlobStorage fallback so a factory request is not swallowed as a blob call.
	// Created above and joined to the resource-group purge cascade.
	if dataFactoryHandler != nil {
		hs = append(hs, joined.purging(dataFactoryHandler))
	}

	// Cognitive Services matches on Microsoft.CognitiveServices/accounts: a
	// distinct ARM provider name, so registration order is unconstrained.
	if d.CognitiveServices != nil {
		hs = append(hs, joined.purging(azureaiserver.NewCognitiveServices(d.CognitiveServices)))
	}

	// Azure ML matches on Microsoft.MachineLearningServices: a distinct ARM
	// provider name, so registration order is unconstrained.
	if d.MachineLearning != nil {
		hs = append(hs, joined.purging(azureaiserver.NewMachineLearning(d.MachineLearning)))
	}

	// Azure AI data plane (Azure OpenAI inference + Assistants, AML scoring).
	// Matches on /openai/ and /score, disjoint from the ARM /subscriptions/
	// prefix, so registration order is unconstrained.
	if d.AzureAIDataPlane != nil {
		hs = append(hs, azureaiserver.NewDataPlane(d.AzureAIDataPlane))
	}

	// Azure AI Search: ARM control plane on Microsoft.Search, plus the
	// host/path-routed search data plane (/indexes, /indexers, …).
	if d.SearchControl != nil {
		hs = append(hs, joined.purging(azuresearchserver.NewControl(d.SearchControl)))
	}

	if d.SearchDataPlane != nil {
		hs = append(hs, azuresearchserver.NewDataPlane(d.SearchDataPlane))
	}

	if vmHandler != nil {
		hs = append(hs, joined.purging(vmHandler))
	}

	// Kubernetes data-plane API. Matches /k8s/{uid}/..., disjoint from every
	// other Azure path. Registered before the BlobStorage fallback.
	if d.K8sAPI != nil {
		hs = append(hs, k8sserver.New(d.K8sAPI))
	}

	// Resource Graph matches /providers/Microsoft.ResourceGraph/...,
	// distinct from any service-scoped ARM URL, so registration order is
	// unconstrained relative to the resource handlers above.
	if d.ResourceDiscovery != nil {
		hs = append(hs, resourcegraph.New(d.ResourceDiscovery, d.SubscriptionID))
		// Generic Microsoft.Resources listing (az resource list) at subscription
		// and resource-group scope, backed by the same discovery engine. Gate the
		// RG-scoped variant on group existence so a nonexistent group returns the
		// real 404 ResourceGroupNotFound (the central RG gate cannot see this path;
		// it has no /providers/ segment).
		resourcesHandler := resourcegraph.NewResources(d.ResourceDiscovery, d.SubscriptionID)
		resourcesHandler.SetResourceGroupChecker(rgHandler.Exists)
		resourcesHandler.SetResourceGroupTags(rgHandler.Tags)
		resourcesHandler.SetPredefinedTags(d.PredefinedTags)
		hs = append(hs, resourcesHandler)
		// Unregister is refused while the subscription has resources of the
		// namespace.
		providersHandler.SetInventory(resourcesHandler.HasNamespace)
		// Cost Management query matches any scope ending in
		// /providers/Microsoft.CostManagement/query: a distinct ARM provider
		// name from every other handler, so registration order is unconstrained.
		// Backed by the same discovery engine, priced through services/cost.
		hs = append(hs, costmanagement.New(d.ResourceDiscovery, d.Clock))
	}

	// Managed identities claim Microsoft.ManagedIdentity/userAssignedIdentities:
	// a distinct ARM provider name from every other Azure handler, so
	// registration order is unconstrained. Registered before the BlobStorage
	// fallback.
	if managedIdentityHandler != nil {
		hs = append(hs, joined.purging(managedIdentityHandler))
	}

	if loadTestingHandler != nil {
		hs = append(hs, joined.purging(loadTestingHandler))
	}

	if signalRHandler != nil {
		hs = append(hs, joined.purging(signalRHandler))
	}

	if webPubSubHandler != nil {
		hs = append(hs, joined.purging(webPubSubHandler))
	}

	if communicationHandler != nil {
		hs = append(hs, joined.purging(communicationHandler))
	}

	if digitalTwinsHandler != nil {
		hs = append(hs, joined.purging(digitalTwinsHandler))
	}

	if managedGrafanaHandler != nil {
		hs = append(hs, joined.purging(managedGrafanaHandler))
	}

	if devCenterHandler != nil {
		hs = append(hs, joined.purging(devCenterHandler))
	}

	if purviewHandler != nil {
		hs = append(hs, joined.purging(purviewHandler))
	}

	if chaosStudioHandler != nil {
		hs = append(hs, joined.purging(chaosStudioHandler))
	}

	if elasticSanHandler != nil {
		hs = append(hs, joined.purging(elasticSanHandler))
	}

	if managedLustreHandler != nil {
		hs = append(hs, joined.purging(managedLustreHandler))
	}

	if appConfigHandler != nil {
		hs = append(hs, joined.purging(appConfigHandler))
	}

	// Redis Enterprise claims Microsoft.Cache/redisEnterprise: a distinct resource
	// type from the standard Azure Cache for Redis (Microsoft.Cache/redis), so
	// registration order relative to it is unconstrained.
	if redisEnterpriseHandler != nil {
		hs = append(hs, joined.purging(redisEnterpriseHandler))
	}

	// Health Data Services claims Microsoft.HealthcareApis/workspaces: a distinct
	// provider namespace, so registration order relative to other services is
	// unconstrained.
	if healthcareApisHandler != nil {
		hs = append(hs, joined.purging(healthcareApisHandler))
	}

	// Mongo clusters claim Microsoft.DocumentDB/mongoClusters: a distinct resource
	// type from the Cosmos DB core (Microsoft.DocumentDB/databaseAccounts), so
	// registration order relative to it is unconstrained.
	if mongoClusterHandler != nil {
		hs = append(hs, joined.purging(mongoClusterHandler))
	}

	// Batch claims Microsoft.Batch/batchAccounts: a distinct ARM provider name
	// from every other Azure handler, so registration order is unconstrained.
	if batchHandler != nil {
		hs = append(hs, joined.purging(batchHandler))
	}

	// Stream Analytics claims Microsoft.StreamAnalytics/streamingjobs: a distinct
	// ARM provider name from every other Azure handler, so registration order is
	// unconstrained.
	if streamAnalyticsHandler != nil {
		hs = append(hs, joined.purging(streamAnalyticsHandler))
	}

	// Recovery Services claims Microsoft.RecoveryServices/vaults: a distinct ARM
	// provider name from every other Azure handler, so registration order is
	// unconstrained.
	if recoveryServicesHandler != nil {
		hs = append(hs, joined.purging(recoveryServicesHandler))
	}

	// IoT Hub claims Microsoft.Devices/IotHubs: a distinct ARM provider name from
	// every other Azure handler, so registration order is unconstrained.
	if iotHubHandler != nil {
		hs = append(hs, joined.purging(iotHubHandler))
	}

	// API Management claims Microsoft.ApiManagement (service, deletedservices,
	// locations/{l}/deletedservices, checkNameAvailability): a distinct ARM
	// provider name from every other Azure handler, so registration order is
	// unconstrained.
	if apiManagementHandler != nil {
		hs = append(hs, joined.purging(apiManagementHandler))
	}

	// Logic Apps claims Microsoft.Logic/workflows (and only its enable / disable
	// actions): a distinct ARM provider name from every other Azure handler, so
	// registration order is unconstrained.
	if logicHandler != nil {
		hs = append(hs, joined.purging(logicHandler))
	}

	// SQL virtual machines claim Microsoft.SqlVirtualMachine/sqlVirtualMachines:
	// a distinct ARM provider name from every other Azure handler, so registration
	// order is unconstrained. Registered before the BlobStorage fallback.
	if sqlVMHandler != nil {
		hs = append(hs, joined.purging(sqlVMHandler))
	}

	// Container Apps claim Microsoft.App/{managedEnvironments,containerApps,jobs}: a
	// distinct ARM provider name from every other Azure handler, so registration
	// order is unconstrained. Registered before the BlobStorage fallback.
	if containerAppsHandler != nil {
		hs = append(hs, joined.purging(containerAppsHandler))
	}

	// ACR data-plane catalog API matches /acr/v1/…, disjoint from ARM, and
	// must register before the permissive BlobStorage fallback below.
	if d.ACR != nil {
		hs = append(hs, acr.New(d.ACR))

		// ACR ARM management plane (Microsoft.ContainerRegistry/registries) is
		// an Azure-specific optional capability; register it when the driver
		// implements the manager surface.
		if mgr, ok := d.ACR.(crdriver.AzureRegistryManager); ok {
			hs = append(hs, joined.purging(acr.NewARM(mgr)))
		}
	}

	// Azure Container Instances claims a unique ARM provider
	// (Microsoft.ContainerInstance), so registration order is unconstrained;
	// registered before the BlobStorage fallback.
	if d.ContainerInstances != nil {
		hs = append(hs, joined.purging(containerinstancessrv.New(d.ContainerInstances)))
	}

	// Key Vault secrets data-plane API matches /secrets/…, disjoint from ARM
	// and from the Databricks secrets API (/api/{ver}/secrets), and must
	// register before the permissive BlobStorage fallback below.
	if d.KeyVault != nil {
		hs = append(hs, keyvaultsrv.New(d.KeyVault))
		// Key Vault ARM control plane (Microsoft.KeyVault/vaults). A unique ARM
		// provider name among Azure handlers, so registration order is
		// unconstrained; registered only when the backend implements the
		// KeyVaultVaults surface. Disjoint from the /secrets, /keys and
		// /certificates data-plane handlers below.
		if vaults, ok := d.KeyVault.(secretsdriver.KeyVaultVaults); ok {
			hs = append(hs, joined.purging(keyvaultsrv.NewVaultARM(vaults)))
		}
		// Keys data-plane matches /keys and /deletedkeys, disjoint from the
		// /secrets surface above and from ARM. Registered only when the backend
		// implements the KeyVaultKeys surface.
		if _, ok := d.KeyVault.(secretsdriver.KeyVaultKeys); ok {
			hs = append(hs, keyvaultsrv.NewKeys(d.KeyVault))
		}
		// Certificates data-plane matches /certificates and /deletedcertificates.
		// Registering here, before the permissive Table/Blob storage fallbacks
		// below, is the routing fix: without it certificate requests fall
		// through to storage and return an odata error instead of a Key Vault
		// response. Registered only when the backend implements the surface.
		if _, ok := d.KeyVault.(secretsdriver.KeyVaultCertificates); ok {
			hs = append(hs, keyvaultsrv.NewCerts(d.KeyVault))
		}
	}

	// Table Storage matches the OData table surface (/Tables, /Tables('name'),
	// /{table}(…) entity predicates, and POST /{table} inserts): path shapes
	// that contain parentheses or a bare JSON POST, disjoint from Blob's
	// container/blob paths and Queue's /messages surface. Registered before the
	// permissive Blob fallback.
	// Storage accounts scope the queue and table namespaces the same way they
	// scope blob containers.
	storageAccounts, _ := d.BlobStorage.(storagedriver.AzureStorageAccounts)

	if d.TableStorage != nil {
		hs = append(hs, tablesrv.New(d.TableStorage).WithAccounts(storageAccounts))
	}

	// Queue Storage matches the queue data-plane surface (/{queue}/messages,
	// bare PUT/DELETE /{queue} without restype=container). These shapes are
	// disjoint from Blob (which carries restype=container) and Table (which
	// carries OData parentheses). Registered before the permissive Blob
	// fallback.
	if d.QueueStorage != nil {
		hs = append(hs, queue.New(d.QueueStorage).WithAccounts(storageAccounts))
	}

	// Storage-account ARM control plane (Microsoft.Storage/storageAccounts).
	// Claims only the /providers/Microsoft.Storage/storageAccounts/ management
	// path (which starts with /subscriptions/), disjoint from the blob
	// data-plane fallback below, so it must register before that fallback.
	if storageHandler != nil {
		hs = append(hs, joined.purging(storageHandler))
		joined.movers = append(joined.movers, storageHandler)
	}

	// BlobStorage handler is the data-plane fallback for non-ARM URLs. It
	// must register last so its permissive Matches() doesn't shadow the
	// ARM-specific resource handlers.
	if d.BlobStorage != nil {
		hs = append(hs, blobstorage.New(d.BlobStorage))
	}

	return hs, wiring{
		providers:   providersHandler,
		rg:          rgHandler,
		locks:       locksHandler,
		tags:        tagsHandler,
		deployments: deploymentsHandler,
		iam:         iamHandler,
		routed:      routed,
		scopeTags:   scopeTags,
		hooks:       joined,
	}
}

// databricksDataPlane returns the Databricks workspace data-plane handlers
// when the data plane is enabled. The core handler is driver-backed; the rest
// are self-contained handlers that own their in-memory state and claim
// disjoint /api path prefixes (so their order is unconstrained).
// The stateful ones register with the handler-state store so a snapshot
// carries their data until it moves into the provider. They sit before the
// blob fallback so their REST URLs aren't swallowed.
func databricksDataPlane(d *Drivers) []server.Handler {
	if d.DatabricksDataPlane == nil {
		return nil
	}

	callers, _ := d.DatabricksDataPlane.(dbxdriver.CurrentUsers)

	secretsHandler := secrets.New()
	persistHandlerState(d.HandlerState, "azure/databricks/secrets", secretsHandler)

	tokenHandler := token.New()
	persistHandlerState(d.HandlerState, "azure/databricks/token", tokenHandler)

	gitCredHandler := gitcredentials.New()
	persistHandlerState(d.HandlerState, "azure/databricks/gitcredentials", gitCredHandler)

	reposHandler := repos.New()
	persistHandlerState(d.HandlerState, "azure/databricks/repos", reposHandler)

	dbfsHandler := dbfs.New()
	persistHandlerState(d.HandlerState, "azure/databricks/dbfs", dbfsHandler)

	wsfsHandler := wsfs.New()
	persistHandlerState(d.HandlerState, "azure/databricks/wsfs", wsfsHandler)

	warehousesHandler := sqlwarehouses.New()
	persistHandlerState(d.HandlerState, "azure/databricks/sqlwarehouses", warehousesHandler)

	pipelinesHandler := pipelines.New()
	persistHandlerState(d.HandlerState, "azure/databricks/pipelines", pipelinesHandler)

	servingHandler := serving.New()
	persistHandlerState(d.HandlerState, "azure/databricks/serving", servingHandler)

	catalogHandler := unitycatalog.New()
	persistHandlerState(d.HandlerState, "azure/databricks/unitycatalog", catalogHandler)

	ucStorageHandler := ucstorage.New()
	persistHandlerState(d.HandlerState, "azure/databricks/ucstorage", ucStorageHandler)

	scimHandler := scim.New(callers)
	persistHandlerState(d.HandlerState, "azure/databricks/scim", scimHandler)

	return []server.Handler{
		databricks.NewDataPlane(d.DatabricksDataPlane), hostmeta.New(callers), queryhistory.New(),
		secretsHandler, tokenHandler, gitCredHandler, reposHandler, dbfsHandler, wsfsHandler,
		warehousesHandler, pipelinesHandler, servingHandler, catalogHandler, ucStorageHandler, scimHandler,
	}
}

// persistHandlerState registers h with the handler-state store so a snapshot
// carries its state. A nil store leaves h in memory only; a restore that cannot
// be applied leaves h empty rather than failing server construction.
func persistHandlerState(store *handlerstate.Mock, name string, h handlerstate.Persister) {
	if store == nil {
		return
	}

	_ = store.Register(name, h)
}
