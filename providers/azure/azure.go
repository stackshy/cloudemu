// Package azure provides Azure mock provider factories.
package azure

import (
	"context"
	"maps"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/azure/acr"
	"github.com/stackshy/cloudemu/v2/providers/azure/ai"
	"github.com/stackshy/cloudemu/v2/providers/azure/aks"
	"github.com/stackshy/cloudemu/v2/providers/azure/apimanagement"
	"github.com/stackshy/cloudemu/v2/providers/azure/appconfiguration"
	"github.com/stackshy/cloudemu/v2/providers/azure/applicationgateway"
	"github.com/stackshy/cloudemu/v2/providers/azure/armdeployments"
	"github.com/stackshy/cloudemu/v2/providers/azure/armoverlay"
	"github.com/stackshy/cloudemu/v2/providers/azure/aro"
	"github.com/stackshy/cloudemu/v2/providers/azure/bastion"
	"github.com/stackshy/cloudemu/v2/providers/azure/batch"
	"github.com/stackshy/cloudemu/v2/providers/azure/blobstorage"
	"github.com/stackshy/cloudemu/v2/providers/azure/cache"
	"github.com/stackshy/cloudemu/v2/providers/azure/chaosstudio"
	"github.com/stackshy/cloudemu/v2/providers/azure/communication"
	"github.com/stackshy/cloudemu/v2/providers/azure/containerapps"
	"github.com/stackshy/cloudemu/v2/providers/azure/containerinstances"
	"github.com/stackshy/cloudemu/v2/providers/azure/cosmosdb"
	"github.com/stackshy/cloudemu/v2/providers/azure/cosmospostgresql"
	"github.com/stackshy/cloudemu/v2/providers/azure/costmanagement"
	"github.com/stackshy/cloudemu/v2/providers/azure/databricks"
	"github.com/stackshy/cloudemu/v2/providers/azure/datafactory"
	"github.com/stackshy/cloudemu/v2/providers/azure/devcenter"
	"github.com/stackshy/cloudemu/v2/providers/azure/digitaltwins"
	"github.com/stackshy/cloudemu/v2/providers/azure/dns"
	"github.com/stackshy/cloudemu/v2/providers/azure/elasticsan"
	"github.com/stackshy/cloudemu/v2/providers/azure/eventgrid"
	"github.com/stackshy/cloudemu/v2/providers/azure/eventhub"
	"github.com/stackshy/cloudemu/v2/providers/azure/firewall"
	"github.com/stackshy/cloudemu/v2/providers/azure/frontdoor"
	"github.com/stackshy/cloudemu/v2/providers/azure/functions"
	"github.com/stackshy/cloudemu/v2/providers/azure/healthcareapis"
	"github.com/stackshy/cloudemu/v2/providers/azure/iam"
	"github.com/stackshy/cloudemu/v2/providers/azure/insights"
	"github.com/stackshy/cloudemu/v2/providers/azure/insightscomponents"
	"github.com/stackshy/cloudemu/v2/providers/azure/iothub"
	"github.com/stackshy/cloudemu/v2/providers/azure/keyvault"
	"github.com/stackshy/cloudemu/v2/providers/azure/kusto"
	"github.com/stackshy/cloudemu/v2/providers/azure/loadbalancer"
	"github.com/stackshy/cloudemu/v2/providers/azure/loadtesting"
	"github.com/stackshy/cloudemu/v2/providers/azure/loganalytics"
	"github.com/stackshy/cloudemu/v2/providers/azure/logic"
	"github.com/stackshy/cloudemu/v2/providers/azure/managedcassandra"
	"github.com/stackshy/cloudemu/v2/providers/azure/managedgrafana"
	"github.com/stackshy/cloudemu/v2/providers/azure/managedidentity"
	"github.com/stackshy/cloudemu/v2/providers/azure/managedlustre"
	"github.com/stackshy/cloudemu/v2/providers/azure/managementlocks"
	"github.com/stackshy/cloudemu/v2/providers/azure/mongocluster"
	"github.com/stackshy/cloudemu/v2/providers/azure/monitor"
	"github.com/stackshy/cloudemu/v2/providers/azure/mysqlflex"
	"github.com/stackshy/cloudemu/v2/providers/azure/notificationhubs"
	"github.com/stackshy/cloudemu/v2/providers/azure/postgresflex"
	"github.com/stackshy/cloudemu/v2/providers/azure/predefinedtags"
	"github.com/stackshy/cloudemu/v2/providers/azure/privatedns"
	"github.com/stackshy/cloudemu/v2/providers/azure/purview"
	"github.com/stackshy/cloudemu/v2/providers/azure/recoveryservices"
	"github.com/stackshy/cloudemu/v2/providers/azure/redisenterprise"
	"github.com/stackshy/cloudemu/v2/providers/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/providers/azure/rpregistration"
	"github.com/stackshy/cloudemu/v2/providers/azure/search"
	"github.com/stackshy/cloudemu/v2/providers/azure/servicebus"
	"github.com/stackshy/cloudemu/v2/providers/azure/signalr"
	"github.com/stackshy/cloudemu/v2/providers/azure/sql"
	"github.com/stackshy/cloudemu/v2/providers/azure/sqlvirtualmachine"
	"github.com/stackshy/cloudemu/v2/providers/azure/streamanalytics"
	"github.com/stackshy/cloudemu/v2/providers/azure/subscriptions"
	"github.com/stackshy/cloudemu/v2/providers/azure/synapse"
	"github.com/stackshy/cloudemu/v2/providers/azure/tablestorage"
	"github.com/stackshy/cloudemu/v2/providers/azure/tagsatscope"
	"github.com/stackshy/cloudemu/v2/providers/azure/virtualmachines"
	"github.com/stackshy/cloudemu/v2/providers/azure/vnet"
	"github.com/stackshy/cloudemu/v2/providers/azure/webpubsub"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	aksdriver "github.com/stackshy/cloudemu/v2/services/aks/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// aksDiscovery adapts the AKS mock to the resourcediscovery KubernetesClusters
// capability, so AKS managed clusters and agent pools surface in Resource
// Graph.
type aksDiscovery struct{ m *aks.Mock }

func (a aksDiscovery) DiscoverClusters(ctx context.Context) ([]resourcediscovery.DiscoveredCluster, error) {
	clusters, err := a.m.ListClusters(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]resourcediscovery.DiscoveredCluster, 0, len(clusters))

	for i := range clusters {
		c := clusters[i]

		props := map[string]any{}
		if c.PowerState != "" {
			props["powerState"] = map[string]any{"code": c.PowerState}
		}

		if c.KubernetesVersion != "" {
			props["kubernetesVersion"] = c.KubernetesVersion
		}

		pools, err := a.m.ListAgentPools(ctx, c.ResourceGroup, c.Name)
		if err != nil {
			return nil, err
		}

		out = append(out, resourcediscovery.DiscoveredCluster{
			Name:          c.Name,
			Region:        c.Location,
			ResourceGroup: c.ResourceGroup,
			Tags:          c.Tags,
			NodeGroups:    aksNodeGroups(pools),
			Attrs: resourcediscovery.Attributes{
				SKUTier:    c.Tier,
				Properties: props,
			},
		})
	}

	return out, nil
}

// NewPropertyOverlay returns an empty store for the ARM properties no handler
// models, for a server built from a driver set that carries none. It is in no
// snapshot; Provider.PropertyOverlay is.
func NewPropertyOverlay() *armoverlay.Mock {
	return armoverlay.New(nil)
}

// aksNodeGroups projects each agent pool's cost signals (vmSize as sku,
// scaleSetPriority for Spot detection, count, mode, osType) onto the
// per-node-group Attributes the walker emits.
func aksNodeGroups(pools []aksdriver.AgentPool) []resourcediscovery.DiscoveredNodeGroup {
	out := make([]resourcediscovery.DiscoveredNodeGroup, 0, len(pools))

	for i := range pools {
		p := &pools[i]

		props := map[string]any{"count": int(p.Count)}
		if p.ScaleSetPriority != "" {
			props["scaleSetPriority"] = p.ScaleSetPriority
		}

		if p.Mode != "" {
			props["mode"] = p.Mode
		}

		if p.OSType != "" {
			props["osType"] = p.OSType
		}

		out = append(out, resourcediscovery.DiscoveredNodeGroup{
			Name:  p.Name,
			Attrs: resourcediscovery.Attributes{SKU: p.VMSize, Properties: props},
		})
	}

	return out
}

// Provider holds all Azure services. Each service field with driver calls is
// the service's API: every driver call made through it runs the provider's
// interceptor chain. A field whose mock has no context-first method keeps
// the mock.
type Provider struct {
	BlobStorage      *blobstorage.API        `snapshot:"blobstorage"`
	VirtualMachines  *virtualmachines.API    `snapshot:"virtualmachines"`
	CosmosDB         *cosmosdb.API           `snapshot:"cosmosdb"`
	ManagedCassandra *managedcassandra.API   `snapshot:"managedcassandra"`
	CosmosPostgreSQL *cosmospostgresql.API   `snapshot:"cosmospostgresql"`
	Functions        *functions.API          `snapshot:"functions"`
	VNet             *vnet.API               `snapshot:"vnet"`
	Monitor          *monitor.API            `snapshot:"monitor"`
	IAM              *iam.API                `snapshot:"iam"`
	DNS              *dns.API                `snapshot:"dns"`
	LB               *loadbalancer.API       `snapshot:"lb"`
	AppGateway       *applicationgateway.API `snapshot:"appgateway"`
	Firewall         *firewall.API           `snapshot:"firewall"`
	Bastion          *bastion.API            `snapshot:"bastion"`
	FrontDoor        *frontdoor.API          `snapshot:"frontdoor"`
	PrivateDNS       *privatedns.API         `snapshot:"privatedns"`
	ServiceBus       *servicebus.API         `snapshot:"servicebus"`
	// QueueStorage backs the Azure Queue Storage data-plane handler. It reuses
	// the messagequeue provider, but is a distinct instance from ServiceBus so
	// the two services keep separate queue namespaces.
	QueueStorage *servicebus.API `snapshot:"queuestorage"`
	// TableStorage backs the Azure Table Storage data-plane handler.
	TableStorage       *tablestorage.API       `snapshot:"tablestorage"`
	Cache              *cache.API              `snapshot:"cache"`
	KeyVault           *keyvault.API           `snapshot:"keyvault"`
	LogAnalytics       *loganalytics.API       `snapshot:"loganalytics"`
	NotificationHubs   *notificationhubs.API   `snapshot:"notificationhubs"`
	ACR                *acr.API                `snapshot:"acr"`
	ContainerInstances *containerinstances.API `snapshot:"containerinstances"`
	EventGrid          *eventgrid.API          `snapshot:"eventgrid"`
	EventHub           *eventhub.API           `snapshot:"eventhub"`
	Synapse            *synapse.API            `snapshot:"synapse"`
	Kusto              *kusto.API              `snapshot:"kusto"`
	SQL                *sql.API                `snapshot:"sql"`
	PostgresFlex       *postgresflex.API       `snapshot:"postgresflex"`
	MySQLFlex          *mysqlflex.API          `snapshot:"mysqlflex"`
	AKS                *aks.API                `snapshot:"aks"`
	ARO                *aro.API                `snapshot:"aro"`
	Databricks         *databricks.API         `snapshot:"databricks"`
	DataFactory        *datafactory.API        `snapshot:"datafactory"`
	AI                 *ai.API                 `snapshot:"ai"`
	Search             *search.API             `snapshot:"search"`
	ManagedIdentity    *managedidentity.API    `snapshot:"managedidentity"`
	SQLVirtualMachine  *sqlvirtualmachine.API  `snapshot:"sqlvirtualmachine"`
	ContainerApps      *containerapps.API      `snapshot:"containerapps"`
	LoadTesting        *loadtesting.API        `snapshot:"loadtesting"`
	SignalR            *signalr.API            `snapshot:"signalr"`
	WebPubSub          *webpubsub.API          `snapshot:"webpubsub"`
	Communication      *communication.API      `snapshot:"communication"`
	DigitalTwins       *digitaltwins.API       `snapshot:"digitaltwins"`
	ManagedGrafana     *managedgrafana.API     `snapshot:"managedgrafana"`
	AppInsights        *insightscomponents.API `snapshot:"appinsights"`
	Insights           *insights.API           `snapshot:"insights"`
	ManagementLocks    *managementlocks.API    `snapshot:"managementlocks"`
	ARMDeployments     *armdeployments.API     `snapshot:"armdeployments"`
	ScopeTags          *tagsatscope.API        `snapshot:"scopetags"`
	PredefinedTags     *predefinedtags.API     `snapshot:"predefinedtags"`
	RPRegistration     *rpregistration.API     `snapshot:"rpregistration"`
	DevCenter          *devcenter.API          `snapshot:"devcenter"`
	Purview            *purview.API            `snapshot:"purview"`
	ChaosStudio        *chaosstudio.API        `snapshot:"chaosstudio"`
	ElasticSan         *elasticsan.API         `snapshot:"elasticsan"`
	ManagedLustre      *managedlustre.API      `snapshot:"managedlustre"`
	AppConfiguration   *appconfiguration.API   `snapshot:"appconfiguration"`
	RedisEnterprise    *redisenterprise.API    `snapshot:"redisenterprise"`
	MongoCluster       *mongocluster.API       `snapshot:"mongocluster"`
	Batch              *batch.API              `snapshot:"batch"`
	StreamAnalytics    *streamanalytics.API    `snapshot:"streamanalytics"`
	RecoveryServices   *recoveryservices.API   `snapshot:"recoveryservices"`
	IoTHub             *iothub.API             `snapshot:"iothub"`
	Logic              *logic.API              `snapshot:"logic"`
	HealthcareApis     *healthcareapis.API     `snapshot:"healthcareapis"`
	APIManagement      *apimanagement.API      `snapshot:"apimanagement"`
	Subscriptions      *subscriptions.API      `snapshot:"subscriptions"`
	ResourceGroups     *resourcegroups.API     `snapshot:"resourcegroups"`
	Operations         *operations.API         `snapshot:"operations"`
	PropertyOverlay    *armoverlay.Mock        `snapshot:"propertyoverlay"`

	ResourceDiscovery *resourcediscovery.Engine
	// CostManagement prices the resources of ResourceDiscovery. It holds no
	// state, so it has no snapshot key.
	CostManagement *costmanagement.API

	// SubscriptionID is the Azure subscription id this provider serves. Azure
	// uses the account id as the subscription id (see the resourcediscovery.New
	// call below, which passes o.AccountID as the subscription). Subscriptions
	// holds every one that exists.
	SubscriptionID string
	// Region is the Azure location this provider serves.
	Region string

	// EnforceAuth mirrors config.Options.EnforceAuth: when true the Azure wire
	// server validates the claims of each request's Bearer token (audience,
	// expiry, principal) and rejects bad/missing tokens with 401. The token
	// signature is not verified (cloudemu has no Azure AD signing key). Off by
	// default.
	EnforceAuth bool
	// Clock is the time source this provider was created with, so the wire
	// server's gates follow the same clock.
	Clock config.Clock
}

// maxOperations caps the operation records of the provider; the oldest go
// first.
const maxOperations = 50000

// New creates a new Azure provider with all mock services.
func New(opts ...config.Option) *Provider {
	o := config.NewOptions(opts...)
	ops := operations.New(o.Clock, operations.Limits{Total: maxOperations})
	chain := intercept.New(o, "azure", intercept.WithOperations(ops))
	p := &Provider{
		BlobStorage:        blobstorage.NewAPI(blobstorage.New(o), chain, "blobstorage"),
		VirtualMachines:    virtualmachines.NewAPI(virtualmachines.New(o), chain, "virtualmachines"),
		CosmosDB:           cosmosdb.NewAPI(cosmosdb.New(o), chain, "cosmosdb"),
		ManagedCassandra:   managedcassandra.NewAPI(managedcassandra.New(o), chain, "managedcassandra"),
		CosmosPostgreSQL:   cosmospostgresql.NewAPI(cosmospostgresql.New(o), chain, "cosmospostgresql"),
		Functions:          functions.NewAPI(functions.New(o), chain, "functions"),
		VNet:               vnet.NewAPI(vnet.New(o), chain, "vnet"),
		Monitor:            monitor.NewAPI(monitor.New(o), chain, "monitor"),
		IAM:                iam.NewAPI(iam.New(o), chain, "iam"),
		DNS:                dns.NewAPI(dns.New(o), chain, "dns"),
		LB:                 loadbalancer.NewAPI(loadbalancer.New(o), chain, "loadbalancer"),
		AppGateway:         applicationgateway.NewAPI(applicationgateway.New(o), chain, "applicationgateway"),
		Firewall:           firewall.NewAPI(firewall.New(o), chain, "firewall"),
		Bastion:            bastion.NewAPI(bastion.New(o), chain, "bastion"),
		FrontDoor:          frontdoor.NewAPI(frontdoor.New(o), chain, "frontdoor"),
		PrivateDNS:         privatedns.NewAPI(privatedns.New(o), chain, "privatedns"),
		ServiceBus:         servicebus.NewAPI(servicebus.New(o), chain, "servicebus"),
		QueueStorage:       servicebus.NewAPI(servicebus.New(o), chain, "queuestorage"),
		TableStorage:       tablestorage.NewAPI(tablestorage.New(o), chain, "tablestorage"),
		Cache:              cache.NewAPI(cache.New(o), chain, "cache"),
		KeyVault:           keyvault.NewAPI(keyvault.New(o), chain, "keyvault"),
		LogAnalytics:       loganalytics.NewAPI(loganalytics.New(o), chain, "loganalytics"),
		NotificationHubs:   notificationhubs.NewAPI(notificationhubs.New(o), chain, "notificationhubs"),
		ACR:                acr.NewAPI(acr.New(o), chain, "acr"),
		ContainerInstances: containerinstances.NewAPI(containerinstances.New(o), chain, "containerinstances"),
		EventGrid:          eventgrid.NewAPI(eventgrid.New(o), chain, "eventgrid"),
		EventHub:           eventhub.NewAPI(eventhub.New(o), chain, "eventhub"),
		Synapse:            synapse.NewAPI(synapse.New(), chain, "synapse"),
		Kusto:              kusto.NewAPI(kusto.New(o), chain, "kusto"),
		SQL:                sql.NewAPI(sql.New(o), chain, "sql"),
		PostgresFlex:       postgresflex.NewAPI(postgresflex.New(o), chain, "postgresflex"),
		MySQLFlex:          mysqlflex.NewAPI(mysqlflex.New(o), chain, "mysqlflex"),
		AKS:                aks.NewAPI(aks.New(o), chain, "aks"),
		ARO:                aro.NewAPI(aro.New(o), chain, "aro"),
		Databricks:         databricks.NewAPI(databricks.New(o), chain, "databricks"),
		DataFactory:        datafactory.NewAPI(datafactory.New(o), chain, "datafactory"),
		AI:                 ai.NewAPI(ai.New(o), chain, "ai"),
		Search:             search.NewAPI(search.New(o), chain, "search"),
		ManagedIdentity:    managedidentity.NewAPI(managedidentity.New(o), chain, "managedidentity"),
		SQLVirtualMachine:  sqlvirtualmachine.NewAPI(sqlvirtualmachine.New(o), chain, "sqlvirtualmachine"),
		ContainerApps:      containerapps.NewAPI(containerapps.New(o), chain, "containerapps"),
		LoadTesting:        loadtesting.NewAPI(loadtesting.New(o), chain, "loadtesting"),
		SignalR:            signalr.NewAPI(signalr.New(o), chain, "signalr"),
		WebPubSub:          webpubsub.NewAPI(webpubsub.New(o), chain, "webpubsub"),
		Communication:      communication.NewAPI(communication.New(o), chain, "communication"),
		DigitalTwins:       digitaltwins.NewAPI(digitaltwins.New(o), chain, "digitaltwins"),
		ManagedGrafana:     managedgrafana.NewAPI(managedgrafana.New(o), chain, "managedgrafana"),
		AppInsights:        insightscomponents.NewAPI(insightscomponents.New(o.Clock), chain, "insightscomponents"),
		Insights:           insights.NewAPI(insights.New(o), chain, "insights"),
		ManagementLocks:    managementlocks.NewAPI(managementlocks.New(), chain, "managementlocks"),
		ARMDeployments:     armdeployments.NewAPI(armdeployments.New(), chain, "armdeployments"),
		ScopeTags:          tagsatscope.NewAPI(tagsatscope.New(), chain, "tagsatscope"),
		PredefinedTags:     predefinedtags.NewAPI(predefinedtags.New(), chain, "predefinedtags"),
		RPRegistration:     rpregistration.NewAPI(rpregistration.New(), chain, "rpregistration"),
		DevCenter:          devcenter.NewAPI(devcenter.New(o), chain, "devcenter"),
		Purview:            purview.NewAPI(purview.New(o), chain, "purview"),
		ChaosStudio:        chaosstudio.NewAPI(chaosstudio.New(o), chain, "chaosstudio"),
		ElasticSan:         elasticsan.NewAPI(elasticsan.New(o), chain, "elasticsan"),
		ManagedLustre:      managedlustre.NewAPI(managedlustre.New(o), chain, "managedlustre"),
		AppConfiguration:   appconfiguration.NewAPI(appconfiguration.New(o), chain, "appconfiguration"),
		RedisEnterprise:    redisenterprise.NewAPI(redisenterprise.New(o), chain, "redisenterprise"),
		MongoCluster:       mongocluster.NewAPI(mongocluster.New(o), chain, "mongocluster"),
		Batch:              batch.NewAPI(batch.New(o), chain, "batch"),
		StreamAnalytics:    streamanalytics.NewAPI(streamanalytics.New(o), chain, "streamanalytics"),
		RecoveryServices:   recoveryservices.NewAPI(recoveryservices.New(o), chain, "recoveryservices"),
		IoTHub:             iothub.NewAPI(iothub.New(o), chain, "iothub"),
		Logic:              logic.NewAPI(logic.New(o), chain, "logic"),
		HealthcareApis:     healthcareapis.NewAPI(healthcareapis.New(o), chain, "healthcareapis"),
		APIManagement:      apimanagement.NewAPI(apimanagement.New(o), chain, "apimanagement"),
		Subscriptions:      subscriptions.NewAPI(subscriptions.New(o), chain, "subscriptions"),
		ResourceGroups:     resourcegroups.NewAPI(resourcegroups.New(o), chain, "resourcegroups"),
		Operations:         operations.NewAPI(ops, chain, "operations"),
		PropertyOverlay:    armoverlay.New(o),
		SubscriptionID:     o.AccountID,
		Region:             o.Region,
		EnforceAuth:        o.EnforceAuth,
		Clock:              o.Clock,
	}
	wireCrossService(p)

	drivers := &resourcediscovery.Drivers{Monitoring: alarmDiscovery{p.Monitor.Mock, p.Insights.Mock}}
	registry := containers.NewRegistry(containers.Cascade)

	for _, m := range p.members() {
		registry.Register(m.Member)
		m.list(drivers)
	}

	registry.Register(lockTrees{p.ManagementLocks.Mock})
	registry.Register(p.PropertyOverlay)

	for _, r := range p.reporters() {
		r.ReportTo(registry, o.AccountID)
	}

	p.ResourceGroups.SetMembers(registry)
	p.ResourceGroups.SetLocks(p.ManagementLocks.Mock)
	p.ResourceGroups.SetSubscriptions(p.Subscriptions.Mock)

	inventory := resourcediscovery.New(resourcediscovery.ProviderAzure, o.AccountID, o.Region, drivers)
	p.ResourceDiscovery = inventory.Intercepted(chain, "resourcegraph")
	p.CostManagement = costmanagement.NewAPI(costmanagement.New(inventory, o.Clock), chain, "costmanagement")
	p.ResourceGroups.SetInventory(resourceIDs(inventory))
	registry.Register(orphans{resourceIDs(inventory), p.heldIn, o.AccountID, p.ResourceGroups.Named})

	return p
}

// resourceIDs lists the ARM ids of all resources e knows.
func resourceIDs(e *resourcediscovery.Engine) func(ctx context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		all, err := e.ListAll(ctx)

		ids := make([]string, 0, len(all))
		for i := range all {
			ids = append(ids, all[i].ARN)
		}

		return ids, err
	}
}

// member is one service that keeps resources in resource groups: they go when
// their group is deleted, and list puts them in the resource lists of the group
// and in Resource Graph.
type member struct {
	scope.Member
	list func(*resourcediscovery.Drivers)
}

func extra(g ...resourcediscovery.GenericResources) func(*resourcediscovery.Drivers) {
	return func(d *resourcediscovery.Drivers) { d.Extra = append(d.Extra, g...) }
}

// unlisted is for records Azure does not list as resources, and withSQL for the
// servers that sqlDiscovery lists.
func unlisted(*resourcediscovery.Drivers) {}

func withSQL(*resourcediscovery.Drivers) {}

// members lists every service that keeps resources in resource groups. A new
// service joins the group delete and the resource inventory with a line here.
func (p *Provider) members() []member {
	return []member{
		{storageMember{p.BlobStorage.Mock, p.QueueStorage.Mock, p.TableStorage.Mock}, func(d *resourcediscovery.Drivers) {
			d.Storage = p.BlobStorage.Mock
		}},
		{p.VirtualMachines.Mock, func(d *resourcediscovery.Drivers) {
			d.Compute = p.VirtualMachines.Mock
			d.ScaleSets = vmssDiscovery{p.VirtualMachines.Mock}
			d.Extra = append(d.Extra, computePlacementDiscovery{p.VirtualMachines.Mock}, computeHostGalleryDiscovery{p.VirtualMachines.Mock})
		}},
		{p.CosmosDB.Mock, func(d *resourcediscovery.Drivers) { d.Database = p.CosmosDB.Mock }},
		{p.ManagedCassandra.Mock, extra(p.cassandraResources()...)},
		{p.CosmosPostgreSQL.Mock, extra(p.cosmosPostgreSQLResources()...)},
		{p.Functions.Mock, func(d *resourcediscovery.Drivers) {
			d.Serverless = p.Functions.Mock
			d.AppServicePlans = appServicePlanDiscovery{p.Functions.Mock}
		}},
		{p.VNet.Mock, func(d *resourcediscovery.Drivers) {
			d.Networking = p.VNet.Mock
			d.Extra = append(d.Extra, p.networkResources()...)
		}},
		{p.DNS.Mock, func(d *resourcediscovery.Drivers) { d.DNS = p.DNS.Mock }},
		{p.LB.Mock, func(d *resourcediscovery.Drivers) { d.LoadBalancer = p.LB.Mock }},
		{p.AppGateway.Mock, extra(p.appGatewayResources()...)},
		{p.Firewall.Mock, extra(p.firewallResources()...)},
		{p.Bastion.Mock, extra(p.bastionResources()...)},
		{p.FrontDoor.Mock, extra(p.frontDoorResources()...)},
		{p.PrivateDNS.Mock, extra(p.privateDNSResources()...)},
		{p.ServiceBus.Mock, func(d *resourcediscovery.Drivers) {
			d.MessageQueue = p.ServiceBus.Mock
			d.Extra = append(d.Extra, p.serviceBusResources()...)
		}},
		{p.Cache.Mock, func(d *resourcediscovery.Drivers) { d.Cache = p.Cache.Mock }},
		{p.KeyVault.Mock, func(d *resourcediscovery.Drivers) {
			d.Secrets = p.KeyVault.Mock
			d.KeyVaults = p.KeyVault.Mock
		}},
		{p.LogAnalytics.Mock, func(d *resourcediscovery.Drivers) { d.Logging = p.LogAnalytics.Mock }},
		{p.NotificationHubs.Mock, func(d *resourcediscovery.Drivers) { d.Notification = p.NotificationHubs.Mock }},
		{p.ACR.Mock, func(d *resourcediscovery.Drivers) { d.ContainerReg = p.ACR.Mock }},
		{p.ContainerInstances.Mock, extra(p.containerInstancesResources()...)},
		{p.EventGrid.Mock, extra(p.eventGridResources()...)},
		{p.EventHub.Mock, extra(p.eventHubResources()...)},
		{p.Synapse.Mock, extra(p.synapseResources()...)},
		{p.Kusto.Mock, extra(p.kustoResources()...)},
		{p.SQL.Mock, func(d *resourcediscovery.Drivers) {
			d.RelationalDB = sqlDiscovery{sql: p.SQL.Mock, mysql: p.MySQLFlex.Mock, pg: p.PostgresFlex.Mock}
		}},
		{p.PostgresFlex.Mock, withSQL},
		{p.MySQLFlex.Mock, withSQL},
		{p.AKS.Mock, func(d *resourcediscovery.Drivers) { d.Kubernetes = aksDiscovery{p.AKS.Mock} }},
		{p.ARO.Mock, extra(aroDiscovery{p.ARO.Mock})},
		{p.Databricks.Mock, func(d *resourcediscovery.Drivers) { d.Databricks = p.Databricks.Mock }},
		{p.DataFactory.Mock, extra(p.dataFactoryResources()...)},
		{p.AI.Mock, extra(azureMLDiscovery{p.AI.Mock})},
		{p.Search.Mock, extra(p.searchResources()...)},
		{p.AppInsights.Mock, extra(p.appInsightsResources()...)},
		{p.Insights.Mock, extra(p.insightsResources()...)},
		{p.ManagedIdentity.Mock, extra(managedIdentityDiscovery{p.ManagedIdentity.Mock})},
		{p.SQLVirtualMachine.Mock, extra(sqlVirtualMachineDiscovery{p.SQLVirtualMachine.Mock})},
		{p.ContainerApps.Mock, extra(containerAppsDiscovery{p.ContainerApps.Mock})},
		{p.LoadTesting.Mock, extra(loadTestDiscovery{p.LoadTesting.Mock})},
		{p.SignalR.Mock, extra(signalRDiscovery{p.SignalR.Mock})},
		{p.WebPubSub.Mock, extra(webPubSubDiscovery{p.WebPubSub.Mock})},
		{p.Communication.Mock, extra(communicationDiscovery{p.Communication.Mock})},
		{p.DigitalTwins.Mock, extra(digitalTwinsDiscovery{p.DigitalTwins.Mock})},
		{p.ManagedGrafana.Mock, extra(managedGrafanaDiscovery{p.ManagedGrafana.Mock})},
		{p.DevCenter.Mock, extra(devCenterDiscovery{p.DevCenter.Mock})},
		{p.Purview.Mock, extra(purviewDiscovery{p.Purview.Mock})},
		{p.ChaosStudio.Mock, extra(chaosStudioDiscovery{p.ChaosStudio.Mock})},
		{p.ElasticSan.Mock, extra(elasticSanDiscovery{p.ElasticSan.Mock})},
		{p.ManagedLustre.Mock, extra(managedLustreDiscovery{p.ManagedLustre.Mock})},
		{p.AppConfiguration.Mock, extra(appConfigurationDiscovery{p.AppConfiguration.Mock})},
		{p.RedisEnterprise.Mock, extra(redisEnterpriseDiscovery{p.RedisEnterprise.Mock})},
		{p.MongoCluster.Mock, extra(mongoClusterDiscovery{p.MongoCluster.Mock})},
		{p.Batch.Mock, extra(batchDiscovery{p.Batch.Mock})},
		{p.StreamAnalytics.Mock, extra(streamAnalyticsDiscovery{p.StreamAnalytics.Mock})},
		{p.RecoveryServices.Mock, extra(recoveryServicesDiscovery{p.RecoveryServices.Mock})},
		{p.IoTHub.Mock, extra(iotHubDiscovery{p.IoTHub.Mock})},
		{p.Logic.Mock, extra(logicWorkflowDiscovery{p.Logic.Mock})},
		{p.HealthcareApis.Mock, extra(healthcareApisDiscovery{p.HealthcareApis.Mock})},
		{p.APIManagement.Mock, extra(apiManagementDiscovery{p.APIManagement.Mock})},
		{p.ARMDeployments.Mock, unlisted},
		{p.ScopeTags.Mock, unlisted},
		{p.IAM.Mock, func(d *resourcediscovery.Drivers) { d.IAM = p.IAM.Mock }},
	}
}

// lockTrees is the lock store as an extension member: the locks on a resource go
// and move with it.
type lockTrees struct{ *managementlocks.Mock }

func (l lockTrees) MoveTree(_ context.Context, mv scope.Move) error {
	l.Mock.MoveTree(mv)

	return nil
}

// reporter is a service that tells the registry which ARM resources it deletes.
type reporter interface {
	ReportTo(registry *containers.Registry, subscription string)
}

func (p *Provider) reporters() []reporter {
	out := []reporter{p.ManagementLocks.Mock}

	for _, m := range p.members() {
		if r, ok := m.Member.(reporter); ok {
			out = append(out, r)
		}
	}

	return out
}

// wireCrossService connects the inter-service dependencies (auto-metrics, log
// sinks, native trigger delivery and event publishing) after every service has
// been constructed.
func wireCrossService(p *Provider) {
	p.Subscriptions.SetTagsAtScope(p.ScopeTags.Mock.Get)
	p.VirtualMachines.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.VirtualMachines.SetNetworkLookup(p.VNet.Mock)
	p.VirtualMachines.SetSubscriptions(p.Subscriptions.Exists)
	p.VNet.SetSubscriptions(p.Subscriptions.Exists)
	p.LB.SetSubscriptions(p.Subscriptions.Exists)
	p.Firewall.SetSubscriptions(p.Subscriptions.Exists)
	p.CosmosPostgreSQL.SetSubscriptions(p.Subscriptions.Exists)
	p.VirtualMachines.SetKeyVault(p.KeyVault.Mock)
	p.VNet.SetVMPower(p.VirtualMachines.Mock)
	p.VNet.SetLoadBalancers(p.LB.Mock)
	p.VNet.SetPrivateDNS(p.PrivateDNS.Mock)
	p.PrivateDNS.SetNetworks(p.VNet.Mock)
	p.LB.SetNetworkInterfaces(p.VNet.Mock)
	p.BlobStorage.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.CosmosDB.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.Functions.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	// Azure Functions invocations write execution logs (and captured stdout/
	// stderr on the real-engine path) to Log Analytics.
	p.Functions.SetLogSink(p.LogAnalytics.Mock)
	p.ServiceBus.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.Cache.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.LogAnalytics.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.NotificationHubs.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.ACR.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.EventGrid.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.Insights.SetMonitoring(p.Monitor.Mock)
	p.Monitor.SetResourceEventPublisher(p.EventGrid.Mock)
	p.EventGrid.SetServiceBusDeliverer(p.ServiceBus.Mock)
	p.EventGrid.SetFunctionInvoker(p.Functions.Mock)
	p.EventGrid.SetStorageQueueDeliverer(p.QueueStorage.Mock)
	// Native trigger delivery: a message enqueued to a Storage queue or Service
	// Bus queue invokes any function whose function.json declares the matching
	// trigger binding (queueTrigger / serviceBusTrigger) for that queue.
	p.QueueStorage.SetFunctionTriggerSink(p.Functions.Mock, "queueTrigger")
	p.ServiceBus.SetFunctionTriggerSink(p.Functions.Mock, "serviceBusTrigger")
	p.BlobStorage.SetEventGridPublisher(p.EventGrid.Mock)
	// A blob created/updated in a bound container invokes any function whose
	// function.json declares a blobTrigger binding on that container.
	p.BlobStorage.SetFunctionTriggerSink(p.Functions.Mock)
	// A Cosmos DB document created/updated in a bound (database, container)
	// invokes any function whose function.json declares a cosmosDBTrigger
	// binding on it, mirroring Cosmos's change feed.
	p.CosmosDB.SetFunctionTriggerSink(p.Functions.Mock)
	p.SQL.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.PostgresFlex.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.MySQLFlex.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.AKS.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.AI.SetMonitoring(p.Monitor.Mock.AutoMetrics())
	p.Search.SetMonitoring(p.Monitor.Mock.AutoMetrics())
}

// Tickables returns the services that do time-driven work, found by
// lifecycle.Discover, in the order one tick runs them: the monitoring service
// after the services that publish metrics (see config.TickPhaser). The serve
// background ticker calls each one on its interval.
func (p *Provider) Tickables() []config.Tickable {
	return lifecycle.Ticks(lifecycle.Discover(p).Tickables)
}

// Close stops the background work of every service (found by
// lifecycle.Discover, like the snapshot services). A reset, a restore and
// shutdown call it on the provider they replace, so no delivery, drain or
// session of the old state keeps running. It never closes an engine: engines
// belong to whoever passed them in (serve closes its own after the final
// save). It is safe to call more than once.
func (p *Provider) Close() error {
	return lifecycle.CloseAll(lifecycle.Discover(p).Closers)
}

// SnapshotServices returns every service the provider snapshots, keyed by the
// snapshot tag on its field.
func (p *Provider) SnapshotServices() (snapshot.Services, error) {
	global, regional, err := snapshot.Discover(p)
	if err != nil {
		return nil, err
	}

	maps.Copy(regional, global)

	return regional, nil
}

// sqlDiscovery adapts the Azure relational mocks (SQL logical servers plus
// MySQL/PostgreSQL Flexible Servers) to the resourcediscovery
// RelationalDatabases capability, so they surface in Resource Graph.
type sqlDiscovery struct {
	sql   *sql.Mock
	mysql *mysqlflex.Mock
	pg    *postgresflex.Mock
}

func (d sqlDiscovery) DiscoverDatabases(
	ctx context.Context,
) ([]resourcediscovery.DiscoveredDatabase, error) {
	const tierKey = "tier"

	clusters, err := d.sql.DescribeClusters(ctx, nil)
	if err != nil {
		return nil, err
	}

	out := make([]resourcediscovery.DiscoveredDatabase, 0, len(clusters))

	for i := range clusters {
		out = append(out, resourcediscovery.DiscoveredDatabase{
			Name: clusters[i].ID, Type: resourcediscovery.TypeSQLServer,
			ARN: clusters[i].ARN, Tags: clusters[i].Tags,
			Attrs: resourcediscovery.Attributes{
				Properties: nonEmptyProps(map[string]any{"version": clusters[i].EngineVersion}),
			},
		})

		dbs, dbErr := d.sql.ListDatabases(ctx, clusters[i].ID)
		if dbErr != nil {
			return nil, dbErr
		}

		for j := range dbs {
			db := &dbs[j]
			out = append(out, resourcediscovery.DiscoveredDatabase{
				Name: db.Name, Type: resourcediscovery.TypeSQLDatabase, ARN: db.ARN,
				Attrs: resourcediscovery.Attributes{
					SKU:     db.SKUName,
					SKUTier: db.SKUTier,
					Properties: nonEmptyProps(map[string]any{
						"zoneRedundant":               db.ZoneRedundant,
						"currentServiceObjectiveName": db.ServiceObjectiveName,
						"currentSku":                  map[string]any{"name": db.SKUName, tierKey: db.SKUTier, "capacity": db.SKUCapacity},
					}),
				},
			})
		}
	}

	myInsts, err := d.mysql.DescribeInstances(ctx, nil)
	if err != nil {
		return nil, err
	}

	out = appendFlexServers(out, myInsts, resourcediscovery.TypeMySQLFlex)

	pgInsts, err := d.pg.DescribeInstances(ctx, nil)
	if err != nil {
		return nil, err
	}

	out = appendFlexServers(out, pgInsts, resourcediscovery.TypePostgresFlex)

	mis, err := d.sql.ListManagedInstances(ctx)
	if err != nil {
		return nil, err
	}

	for i := range mis {
		out = append(out, resourcediscovery.DiscoveredDatabase{
			Name: mis[i].Name, Type: resourcediscovery.TypeManagedInstance,
			Region: mis[i].Location, ARN: mis[i].ARN, Tags: mis[i].Tags,
			Attrs: resourcediscovery.Attributes{
				SKU: mis[i].SKUName,
				Properties: nonEmptyProps(map[string]any{
					"vCores":             mis[i].VCores,
					"storageSizeInGB":    mis[i].StorageGB,
					tierKey:              mis[i].SKUTier,
					"licenseType":        mis[i].LicenseType,
					"storageAccountType": mis[i].StorageAccountType,
				}),
			},
		})
	}

	return out, nil
}

// vmssDiscovery projects the VM Scale Sets stored on the virtualmachines mock
// onto DiscoveredScaleSet for Resource Graph.
type vmssDiscovery struct{ m *virtualmachines.Mock }

func (v vmssDiscovery) DiscoverScaleSets(ctx context.Context) ([]resourcediscovery.DiscoveredScaleSet, error) {
	sets, err := v.m.ListScaleSets(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]resourcediscovery.DiscoveredScaleSet, 0, len(sets))

	for i := range sets {
		s := &sets[i]

		profile := map[string]any{}
		if s.Priority != "" {
			profile["priority"] = s.Priority
		}

		if s.LicenseType != "" {
			profile["licenseType"] = s.LicenseType
		}

		if s.OSType != "" {
			profile["storageProfile"] = map[string]any{"osDisk": map[string]any{"osType": s.OSType}}
		}

		props := map[string]any{}
		if len(profile) > 0 {
			props["virtualMachineProfile"] = profile
		}

		out = append(out, resourcediscovery.DiscoveredScaleSet{
			Name: s.Name, ARN: s.ID, Region: s.Location, Tags: s.Tags,
			Attrs: resourcediscovery.Attributes{
				SKU:         s.SKUName,
				SKUTier:     s.SKUTier,
				SKUCapacity: s.Capacity,
				Properties:  props,
			},
		})
	}

	return out, nil
}

// appServicePlanDiscovery projects the App Service plans stored on the functions
// mock onto DiscoveredAppServicePlan for Resource Graph.
type appServicePlanDiscovery struct{ m *functions.Mock }

func (a appServicePlanDiscovery) DiscoverAppServicePlans(
	ctx context.Context,
) ([]resourcediscovery.DiscoveredAppServicePlan, error) {
	plans, err := a.m.ListAppServicePlans(ctx, "", "")
	if err != nil {
		return nil, err
	}

	out := make([]resourcediscovery.DiscoveredAppServicePlan, 0, len(plans))

	for i := range plans {
		p := &plans[i]

		out = append(out, resourcediscovery.DiscoveredAppServicePlan{
			Name: p.Name, ARN: p.ID, Region: p.Location, Tags: p.Tags,
			Attrs: resourcediscovery.Attributes{
				SKU:         p.SKUName,
				SKUTier:     p.SKUTier,
				SKUCapacity: p.Capacity,
				Kind:        p.Kind,
			},
		})
	}

	return out, nil
}

// flexTier derives the Azure Flexible Server SKU tier (Burstable /
// GeneralPurpose / MemoryOptimized) from the SKU name, which encodes it as a
// prefix in both the current ("Standard_B1ms") and legacy ("B_Gen5_1") naming.
// The prefix list is known-incomplete on purpose: a name outside the listed
// families (e.g. Standard_F*) returns "" as an intentional best-effort fallback
// (a pricing consumer then falls back to sku.name), so an empty tier here is
// deliberate, not a bug, and this is not meant to enumerate every Azure family.
func flexTier(skuName string) string {
	switch {
	case strings.HasPrefix(skuName, "Standard_B"), strings.HasPrefix(skuName, "B_"):
		return "Burstable"
	case strings.HasPrefix(skuName, "Standard_E"), strings.HasPrefix(skuName, "MO_"):
		return "MemoryOptimized"
	case strings.HasPrefix(skuName, "Standard_D"), strings.HasPrefix(skuName, "GP_"):
		return "GeneralPurpose"
	default:
		return ""
	}
}

func appendFlexServers(
	out []resourcediscovery.DiscoveredDatabase, insts []rdsdriver.Instance, typ string,
) []resourcediscovery.DiscoveredDatabase {
	for i := range insts {
		haProps := map[string]any{"mode": insts[i].HighAvailabilityMode}
		if insts[i].StandbyAvailabilityZone != "" {
			haProps["standbyAvailabilityZone"] = insts[i].StandbyAvailabilityZone
		}

		out = append(out, resourcediscovery.DiscoveredDatabase{
			Name: insts[i].ID, Type: typ, Region: insts[i].AvailabilityZone,
			ARN: insts[i].ARN, Tags: insts[i].Tags,
			Attrs: resourcediscovery.Attributes{
				SKU:     insts[i].InstanceClass,
				SKUTier: flexTier(insts[i].InstanceClass),
				Properties: nonEmptyProps(map[string]any{
					"storage":          map[string]any{"storageSizeGB": insts[i].AllocatedStorage},
					"highAvailability": haProps,
					"version":          insts[i].EngineVersion,
				}),
			},
		})
	}

	return out
}

// nonEmptyProps prunes entries that carry no cost information so the Properties
// bag only holds attributes the resource actually has: it drops empty strings,
// zero ints, nil values, and nested map[string]any entries that are (or become,
// after their own recursive pruning) empty. Bools are intentionally preserved
// as-is, including false: real Azure ARG genuinely surfaces properties such as
// properties.zoneRedundant as a bool including false, so emitting false is
// faithful. Returns nil for an empty result.
func nonEmptyProps(m map[string]any) map[string]any {
	for k, v := range m {
		switch val := v.(type) {
		case string:
			if val == "" {
				delete(m, k)
			}
		case int:
			if val == 0 {
				delete(m, k)
			}
		case map[string]any:
			// An inner map that prunes down to nothing carries no cost info:
			// drop it so an empty currentSku/storage object isn't emitted.
			if nonEmptyProps(val) == nil {
				delete(m, k)
			}
		case nil:
			delete(m, k)
		}
	}

	if len(m) == 0 {
		return nil
	}

	return m
}
