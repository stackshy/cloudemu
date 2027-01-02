// Package gcp provides GCP mock provider factories.
package gcp

import (
	"context"
	"maps"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	acmprov "github.com/stackshy/cloudemu/v2/providers/gcp/accesscontextmanager"
	"github.com/stackshy/cloudemu/v2/providers/gcp/alloydb"
	apigatewayprov "github.com/stackshy/cloudemu/v2/providers/gcp/apigateway"
	"github.com/stackshy/cloudemu/v2/providers/gcp/artifactregistry"
	backupdrprov "github.com/stackshy/cloudemu/v2/providers/gcp/backupdr"
	"github.com/stackshy/cloudemu/v2/providers/gcp/bigquery"
	"github.com/stackshy/cloudemu/v2/providers/gcp/bigtable"
	"github.com/stackshy/cloudemu/v2/providers/gcp/binaryauthorization"
	certmanagerprov "github.com/stackshy/cloudemu/v2/providers/gcp/certificatemanager"
	cloudassetprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudasset"
	cloudbillingprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudbilling"
	"github.com/stackshy/cloudemu/v2/providers/gcp/clouddeploy"
	"github.com/stackshy/cloudemu/v2/providers/gcp/clouddns"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudfunctions"
	cloudidsprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudids"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudlogging"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudrun"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudsql"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudtasks"
	"github.com/stackshy/cloudemu/v2/providers/gcp/composer"
	"github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/providers/gcp/datacatalog"
	"github.com/stackshy/cloudemu/v2/providers/gcp/dataform"
	datafusionprov "github.com/stackshy/cloudemu/v2/providers/gcp/datafusion"
	dataplexprov "github.com/stackshy/cloudemu/v2/providers/gcp/dataplex"
	"github.com/stackshy/cloudemu/v2/providers/gcp/dataproc"
	"github.com/stackshy/cloudemu/v2/providers/gcp/datastream"
	"github.com/stackshy/cloudemu/v2/providers/gcp/eventarc"
	"github.com/stackshy/cloudemu/v2/providers/gcp/fcm"
	filestoreprov "github.com/stackshy/cloudemu/v2/providers/gcp/filestore"
	"github.com/stackshy/cloudemu/v2/providers/gcp/firestore"
	"github.com/stackshy/cloudemu/v2/providers/gcp/gcs"
	"github.com/stackshy/cloudemu/v2/providers/gcp/gke"
	gkebackupprov "github.com/stackshy/cloudemu/v2/providers/gcp/gkebackup"
	gkehubprov "github.com/stackshy/cloudemu/v2/providers/gcp/gkehub"
	"github.com/stackshy/cloudemu/v2/providers/gcp/iam"
	kmsprov "github.com/stackshy/cloudemu/v2/providers/gcp/kms"
	"github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	managedkafkaprov "github.com/stackshy/cloudemu/v2/providers/gcp/managedkafka"
	"github.com/stackshy/cloudemu/v2/providers/gcp/memorystore"
	metastoreprov "github.com/stackshy/cloudemu/v2/providers/gcp/metastore"
	"github.com/stackshy/cloudemu/v2/providers/gcp/monitoring"
	"github.com/stackshy/cloudemu/v2/providers/gcp/networkconnectivity"
	oauthprov "github.com/stackshy/cloudemu/v2/providers/gcp/oauth"
	privatecaprov "github.com/stackshy/cloudemu/v2/providers/gcp/privateca"
	"github.com/stackshy/cloudemu/v2/providers/gcp/pubsub"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	resourcemanagerprov "github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
	"github.com/stackshy/cloudemu/v2/providers/gcp/scheduler"
	"github.com/stackshy/cloudemu/v2/providers/gcp/secretmanager"
	securesourcemanagerprov "github.com/stackshy/cloudemu/v2/providers/gcp/securesourcemanager"
	"github.com/stackshy/cloudemu/v2/providers/gcp/servicedirectory"
	servicenetworkingprov "github.com/stackshy/cloudemu/v2/providers/gcp/servicenetworking"
	"github.com/stackshy/cloudemu/v2/providers/gcp/serviceusage"
	spannerprov "github.com/stackshy/cloudemu/v2/providers/gcp/spanner"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vertexai"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	vpcaccessprov "github.com/stackshy/cloudemu/v2/providers/gcp/vpcaccess"
	"github.com/stackshy/cloudemu/v2/providers/gcp/workflows"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// gkeDiscovery adapts the GKE mock to the resourcediscovery KubernetesClusters
// capability, so GKE clusters and node pools surface in Cloud Asset Inventory.
type gkeDiscovery struct{ m *gke.Mock }

func (a gkeDiscovery) DiscoverClusters(ctx context.Context) ([]resourcediscovery.DiscoveredCluster, error) {
	// Empty location lists clusters across all regions.
	clusters, err := a.m.ListClusters(ctx, "")
	if err != nil {
		return nil, err
	}

	out := make([]resourcediscovery.DiscoveredCluster, 0, len(clusters))

	for i := range clusters {
		c := clusters[i]
		out = append(out, resourcediscovery.DiscoveredCluster{
			Name:       c.Name,
			Region:     c.Location,
			Tags:       c.ResourceLabels,
			NodeGroups: resourcediscovery.NodeGroupsFromNames(c.NodePoolNames),
		})
	}

	return out, nil
}

// Provider holds all GCP services. Each service field with driver calls is
// the service's API: every driver call made through it runs the provider's
// interceptor chain. A field whose mock has no context-first method keeps
// the mock.
type Provider struct {
	GCS                  *gcs.API                     `snapshot:"gcs"`
	GCE                  *compute.API                 `snapshot:"gce"`
	Firestore            *firestore.API               `snapshot:"firestore"`
	CloudFunctions       *cloudfunctions.API          `snapshot:"cloudfunctions"`
	CloudRun             *cloudrun.API                `snapshot:"cloudrun"`
	VPC                  *vpc.API                     `snapshot:"vpc"`
	CloudMonitoring      *monitoring.API              `snapshot:"cloudmonitoring"`
	IAM                  *iam.API                     `snapshot:"iam"`
	CloudDNS             *clouddns.API                `snapshot:"clouddns"`
	LB                   *loadbalancer.API            `snapshot:"lb"`
	PubSub               *pubsub.API                  `snapshot:"pubsub"`
	Memorystore          *memorystore.API             `snapshot:"memorystore"`
	SecretManager        *secretmanager.API           `snapshot:"secretmanager"`
	CloudLogging         *cloudlogging.API            `snapshot:"cloudlogging"`
	FCM                  *fcm.API                     `snapshot:"fcm"`
	ArtifactRegistry     *artifactregistry.API        `snapshot:"artifactregistry"`
	Eventarc             *eventarc.API                `snapshot:"eventarc"`
	Bigtable             *bigtable.API                `snapshot:"bigtable"`
	BigQuery             *bigquery.API                `snapshot:"bigquery"`
	CloudSQL             *cloudsql.API                `snapshot:"cloudsql"`
	AlloyDB              *alloydb.API                 `snapshot:"alloydb"`
	GKE                  *gke.API                     `snapshot:"gke"`
	VertexAI             *vertexai.API                `snapshot:"vertexai"`
	Spanner              *spannerprov.API             `snapshot:"spanner"`
	Dataproc             *dataproc.API                `snapshot:"dataproc"`
	Datastream           *datastream.API              `snapshot:"datastream"`
	CertificateManager   *certmanagerprov.API         `snapshot:"certificatemanager"`
	AccessContextManager *acmprov.API                 `snapshot:"accesscontextmanager"`
	PrivateCA            *privatecaprov.API           `snapshot:"privateca"`
	KMS                  *kmsprov.API                 `snapshot:"kms"`
	Dataplex             *dataplexprov.API            `snapshot:"dataplex"`
	Metastore            *metastoreprov.API           `snapshot:"metastore"`
	VPCAccess            *vpcaccessprov.API           `snapshot:"vpcaccess"`
	CloudIDS             *cloudidsprov.API            `snapshot:"cloudids"` //nolint:revive // renaming breaks library users
	ManagedKafka         *managedkafkaprov.API        `snapshot:"managedkafka"`
	BackupDR             *backupdrprov.API            `snapshot:"backupdr"`
	SecureSourceManager  *securesourcemanagerprov.API `snapshot:"securesourcemanager"`
	NetworkConnectivity  *networkconnectivity.API     `snapshot:"networkconnectivity"`
	Composer             *composer.API                `snapshot:"composer"`
	CloudDeploy          *clouddeploy.API             `snapshot:"clouddeploy"`
	Workflows            *workflows.API               `snapshot:"workflows"`
	Scheduler            *scheduler.API               `snapshot:"scheduler"`
	CloudTasks           *cloudtasks.API              `snapshot:"cloudtasks"`
	BinaryAuthorization  *binaryauthorization.API     `snapshot:"binaryauthorization"`
	ServiceDirectory     *servicedirectory.API        `snapshot:"servicedirectory"`
	Dataform             *dataform.API                `snapshot:"dataform"`
	APIGateway           *apigatewayprov.API          `snapshot:"apigateway"`
	DataCatalog          *datacatalog.API             `snapshot:"datacatalog"`
	GKEBackup            *gkebackupprov.API           `snapshot:"gkebackup"`
	GKEHub               *gkehubprov.API              `snapshot:"gkehub"`
	DataFusion           *datafusionprov.API          `snapshot:"datafusion"`
	Filestore            *filestoreprov.API           `snapshot:"filestore"`
	CloudBilling         *cloudbillingprov.API        `snapshot:"cloudbilling"`
	OAuth                *oauthprov.API               `snapshot:"oauth"`
	ServiceNetworking    *servicenetworkingprov.API   `snapshot:"servicenetworking"`
	ServiceUsage         *serviceusage.API            `snapshot:"serviceusage"`
	// CloudAsset holds the Cloud Asset Inventory feeds; asset search reads
	// the other services through ResourceDiscovery.
	CloudAsset *cloudassetprov.API `snapshot:"cloudasset"`
	// ResourceIAM holds the getIamPolicy/setIamPolicy policies of resources
	// with no IAM model of their own (BigQuery, Spanner, Cloud DNS, ...).
	ResourceIAM *resourceiam.API `snapshot:"resourceiam"`
	// ResourceManager holds Cloud Resource Manager projects.
	ResourceManager *resourcemanagerprov.API `snapshot:"resourcemanager"`
	// Operations holds the records of the long-running operations the services
	// started, which a client polls.
	Operations *operations.API `snapshot:"operations"`

	ResourceDiscovery *resourcediscovery.Engine

	// ProjectID and Region record the identity this provider was created with,
	// so callers (e.g. a standalone server) can wire them without re-reading
	// the options.
	ProjectID string
	Region    string
	// Clock is the time source this provider was created with, exposed so a
	// standalone server can drive time-stamped observers (e.g. the Cloud Audit
	// Log recorder) off the same clock, deterministic under a FakeClock.
	Clock config.Clock

	// EnforceAuth mirrors config.Options.EnforceAuth: when true the GCP wire server
	// requires a valid bearer token on each request. Off by default.
	EnforceAuth bool
}

// operationsPerParent is how many operations the provider keeps for each
// parent, such as a project's location. Past it the oldest is dropped.
const operationsPerParent = 1000

// New creates a new GCP provider with all mock services.
func New(opts ...config.Option) *Provider {
	o := config.NewOptions(opts...)
	ops := operations.New(o.Clock, operations.Limits{PerParent: operationsPerParent})
	projects := resourcemanagerprov.New(o, ops)
	chain := intercept.New(o, "gcp", intercept.WithOperations(ops), intercept.WithInterceptor(projectCheck{projects}))
	p := &Provider{
		GCS:                  gcs.NewAPI(gcs.New(o), chain, "gcs"),
		GCE:                  compute.NewAPI(compute.New(o), chain, "compute"),
		Firestore:            firestore.NewAPI(firestore.New(o), chain, "firestore"),
		CloudFunctions:       cloudfunctions.NewAPI(cloudfunctions.New(o), chain, "cloudfunctions"),
		CloudRun:             cloudrun.NewAPI(cloudrun.New(o), chain, "cloudrun"),
		VPC:                  vpc.NewAPI(vpc.New(o), chain, "vpc"),
		CloudMonitoring:      monitoring.NewAPI(monitoring.New(o), chain, "monitoring"),
		IAM:                  iam.NewAPI(iam.New(o), chain, "iam"),
		CloudDNS:             clouddns.NewAPI(clouddns.New(o, ops), chain, "clouddns"),
		LB:                   loadbalancer.NewAPI(loadbalancer.New(o), chain, "loadbalancer"),
		PubSub:               pubsub.NewAPI(pubsub.New(o), chain, "pubsub"),
		Memorystore:          memorystore.NewAPI(memorystore.New(o), chain, "memorystore"),
		SecretManager:        secretmanager.NewAPI(secretmanager.New(o), chain, "secretmanager"),
		CloudLogging:         cloudlogging.NewAPI(cloudlogging.New(o), chain, "cloudlogging"),
		FCM:                  fcm.NewAPI(fcm.New(o), chain, "fcm"),
		ArtifactRegistry:     artifactregistry.NewAPI(artifactregistry.New(o), chain, "artifactregistry"),
		Eventarc:             eventarc.NewAPI(eventarc.New(o), chain, "eventarc"),
		Bigtable:             bigtable.NewAPI(bigtable.New(o, ops), chain, "bigtable"),
		BigQuery:             bigquery.NewAPI(bigquery.New(o), chain, "bigquery"),
		CloudSQL:             cloudsql.NewAPI(cloudsql.New(o), chain, "cloudsql"),
		AlloyDB:              alloydb.NewAPI(alloydb.New(o), chain, "alloydb"),
		GKE:                  gke.NewAPI(gke.New(o, ops), chain, "gke"),
		VertexAI:             vertexai.NewAPI(vertexai.New(o, ops), chain, "vertexai"),
		Spanner:              spannerprov.NewAPI(spannerprov.New(o, ops), chain, "spanner"),
		Dataproc:             dataproc.NewAPI(dataproc.New(o, ops), chain, "dataproc"),
		Datastream:           datastream.NewAPI(datastream.New(o, ops), chain, "datastream"),
		CertificateManager:   certmanagerprov.NewAPI(certmanagerprov.New(o, ops), chain, "certificatemanager"),
		AccessContextManager: acmprov.NewAPI(acmprov.New(o, ops), chain, "accesscontextmanager"),
		PrivateCA:            privatecaprov.NewAPI(privatecaprov.New(o, ops), chain, "privateca"),
		KMS:                  kmsprov.NewAPI(kmsprov.New(o), chain, "kms"),
		Dataplex:             dataplexprov.NewAPI(dataplexprov.New(o, ops), chain, "dataplex"),
		Metastore:            metastoreprov.NewAPI(metastoreprov.New(o, ops), chain, "metastore"),
		VPCAccess:            vpcaccessprov.NewAPI(vpcaccessprov.New(o, ops), chain, "vpcaccess"),
		CloudIDS:             cloudidsprov.NewAPI(cloudidsprov.New(o, ops), chain, "cloudids"),
		ManagedKafka:         managedkafkaprov.NewAPI(managedkafkaprov.New(o, ops), chain, "managedkafka"),
		BackupDR:             backupdrprov.NewAPI(backupdrprov.New(o, ops), chain, "backupdr"),
		SecureSourceManager:  securesourcemanagerprov.NewAPI(securesourcemanagerprov.New(o, ops), chain, "securesourcemanager"),
		NetworkConnectivity:  networkconnectivity.NewAPI(networkconnectivity.New(o, ops), chain, "networkconnectivity"),
		Composer:             composer.NewAPI(composer.New(o, ops), chain, "composer"),
		CloudDeploy:          clouddeploy.NewAPI(clouddeploy.New(o, ops), chain, "clouddeploy"),
		Workflows:            workflows.NewAPI(workflows.New(o, ops), chain, "workflows"),
		Scheduler:            scheduler.NewAPI(scheduler.New(o), chain, "scheduler"),
		CloudTasks:           cloudtasks.NewAPI(cloudtasks.New(o), chain, "cloudtasks"),
		BinaryAuthorization:  binaryauthorization.NewAPI(binaryauthorization.New(o), chain, "binaryauthorization"),
		ServiceDirectory:     servicedirectory.NewAPI(servicedirectory.New(o), chain, "servicedirectory"),
		Dataform:             dataform.NewAPI(dataform.New(o), chain, "dataform"),
		APIGateway:           apigatewayprov.NewAPI(apigatewayprov.New(o, ops), chain, "apigateway"),
		DataCatalog:          datacatalog.NewAPI(datacatalog.New(o), chain, "datacatalog"),
		GKEBackup:            gkebackupprov.NewAPI(gkebackupprov.New(o, ops), chain, "gkebackup"),
		GKEHub:               gkehubprov.NewAPI(gkehubprov.New(o, ops), chain, "gkehub"),
		DataFusion:           datafusionprov.NewAPI(datafusionprov.New(o, ops), chain, "datafusion"),
		Filestore:            filestoreprov.NewAPI(filestoreprov.New(o), chain, "filestore"),
		CloudBilling:         cloudbillingprov.NewAPI(cloudbillingprov.New(), chain, "cloudbilling"),
		OAuth:                oauthprov.NewAPI(oauthprov.New(o), chain, "oauth"),
		ServiceNetworking:    servicenetworkingprov.NewAPI(servicenetworkingprov.New(o), chain, "servicenetworking"),
		ServiceUsage:         serviceusage.NewAPI(serviceusage.New(projects), chain, "serviceusage"),
		CloudAsset:           cloudassetprov.NewAPI(cloudassetprov.New(o), chain, "cloudasset"),
		ResourceIAM:          resourceiam.NewAPI(resourceiam.New(), chain, "resourceiam"),
		ResourceManager:      resourcemanagerprov.NewAPI(projects, chain, "resourcemanager"),
		Operations:           operations.NewAPI(ops, chain, "operations"),
		ProjectID:            o.ProjectID,
		Region:               o.Region,
		Clock:                o.Clock,
		EnforceAuth:          o.EnforceAuth,
	}
	p.NetworkConnectivity.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.ServiceNetworking.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.ResourceManager.SetDefaultNetworks(p.VPC.Mock)

	for _, s := range p.projectMembers() {
		p.ResourceManager.AddPurger(s)
	}

	p.GCE.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	// Instances and internal forwarding rules lease their IPs in the VPC's
	// subnetworks, the same store internal addresses lease from.
	p.GCE.SetNetworkLookup(p.VPC.Mock)
	p.LB.SetSubnetIPs(p.VPC.Mock)
	p.LB.SetBuckets(p.GCS.Mock)
	// A managed instance group and the backend services that use it are in two
	// services that share the instance group names.
	p.GCE.SetInstanceGroups(p.LB.Mock)
	p.LB.SetInstanceGroupManagers(p.GCE.Mock)
	// A new GKE node pool gets its managed instance groups in Compute Engine.
	p.GKE.SetNodeGroups(p.GCE.Mock)
	p.VPC.SetLeaseHolders(p.GCE.Mock, p.LB.Mock)
	p.VPC.SetInstances(p.GCE.Mock)
	p.GCS.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.Firestore.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.CloudFunctions.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	// Cloud Functions invocations write execution logs (and captured stdout/
	// stderr on the real-engine path) to Cloud Logging.
	p.CloudFunctions.SetLogSink(p.CloudLogging.Mock)
	// A 2nd gen function deploys a Cloud Run service.
	p.CloudFunctions.SetRun(p.CloudRun.Mock)
	p.PubSub.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.Memorystore.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.Memorystore.SetStorage(p.GCS.Mock)
	p.CloudLogging.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.CloudLogging.SetProjectNumbers(p.ResourceManager.Mock.NumberForID)
	p.GCS.SetProjectNumbers(p.ResourceManager.Mock.NumberForID)
	p.KMS.SetAncestry(p.ResourceManager.Mock.GetAncestry)
	// State does not find a project that was purged, NumberForID still does.
	p.KMS.SetProjects(func(ctx context.Context, ref string) bool {
		_, ok := p.ResourceManager.Mock.State(ctx, scope.Scope{Project: ref})
		return ok
	})
	p.GCE.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.CloudTasks.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.Spanner.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.CloudMonitoring.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.PubSub.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.Eventarc.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.CloudRun.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)
	p.CloudLogging.SetProjects(p.ResourceManager.Mock)
	p.FCM.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.ArtifactRegistry.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.Eventarc.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	// Eventarc -> destinations: a matching published event fires the trigger's
	// Cloud Function (in-process Invoke) or Cloud Run service (HTTP delivery at
	// the service URL), mirroring the Pub/Sub -> Cloud Functions wiring.
	p.Eventarc.SetFunctionInvoker(p.CloudFunctions.Mock)
	p.Eventarc.SetCloudRunInvoker(p.CloudRun.Mock)
	// An object change publishes to the topics of the bucket's notification
	// configs and reaches the storage triggers of functions and Eventarc.
	p.GCS.SetEventPublisher(p.PubSub.Mock)
	p.GCS.SetEventReceivers(p.CloudFunctions.Mock, p.Eventarc.Mock)
	// Pub/Sub carries the events of Eventarc triggers, and a publish invokes the
	// functions with a trigger on the topic.
	p.Eventarc.SetTransportPublisher(p.PubSub.Mock)
	p.PubSub.SetTriggerDeliverer(p.Eventarc.Mock)
	p.PubSub.SetFunctionInvoker(p.CloudFunctions.Mock)
	p.CloudMonitoring.SetPubSubPublisher(p.PubSub.Mock)
	p.CloudRun.SetSecretSource(p.SecretManager.Mock)
	// A 2nd gen function is served by a Cloud Run service of its own, so a
	// request to that service runs the function.
	p.CloudRun.SetFunctionInvoker(p.CloudFunctions.Mock)
	// A connector on an existing subnet needs that subnet in the VPC, and a
	// network connector needs an existing network with a free range.
	p.VPCAccess.SetSubnetSource(p.VPC.Mock)
	p.VPCAccess.SetNetworkChecker(p.VPC.Mock)
	p.CloudSQL.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.AlloyDB.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.GKE.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())
	p.VertexAI.SetMonitoring(p.CloudMonitoring.Mock.AutoMetrics())

	inventory := resourcediscovery.New(
		resourcediscovery.ProviderGCP, o.ProjectID, o.Region,
		&resourcediscovery.Drivers{
			Compute:      p.GCE.Mock,
			Networking:   p.VPC.Mock,
			Storage:      p.GCS.Mock,
			Database:     p.Firestore.Mock,
			Serverless:   p.CloudFunctions.Mock,
			Kubernetes:   gkeDiscovery{p.GKE.Mock},
			RelationalDB: gcpRelationalDiscovery{sql: p.CloudSQL.Mock, alloy: p.AlloyDB.Mock},
			Secrets:      p.SecretManager.Mock,
			ContainerReg: p.ArtifactRegistry.Mock,
			MessageQueue: p.PubSub.Mock,
			Notification: p.FCM.Mock,
			DNS:          p.CloudDNS.Mock,
			Logging:      p.CloudLogging.Mock,
			Cache:        p.Memorystore.Mock,
			LoadBalancer: p.LB.Mock,
			Monitoring:   p.CloudMonitoring.Mock,
			IAM:          p.IAM.Mock,
			Extra: []resourcediscovery.GenericResources{
				vertexDiscovery{p.VertexAI.Mock},
			},
		},
	)
	p.ResourceDiscovery = inventory.Intercepted(chain, "cloudasset")
	p.CloudAsset.SetInventory(inventory)
	p.CloudAsset.SetProjectNumberResolver(p.ResourceManager.Mock.IDForNumber)

	return p
}

// projectMembers are the services whose resources go when a deleted project is
// purged.
func (p *Provider) projectMembers() []scope.Purger {
	return []scope.Purger{
		p.GCS.Mock, p.GCE.Mock, p.Firestore.Mock, p.CloudFunctions.Mock, p.VPC.Mock, p.CloudMonitoring.Mock, p.IAM.Mock,
		p.CloudDNS.Mock, p.LB.Mock, p.PubSub.Mock, p.SecretManager.Mock, p.CloudLogging.Mock, p.Eventarc.Mock, p.Bigtable.Mock,
		p.BigQuery.Mock, p.VertexAI.Mock, p.Spanner.Mock, p.Dataproc.Mock, p.Datastream.Mock, p.CertificateManager.Mock,
		p.PrivateCA.Mock, p.KMS.Mock, p.Dataplex.Mock, p.Metastore.Mock, p.VPCAccess.Mock, p.CloudIDS.Mock, p.ManagedKafka.Mock,
		p.BackupDR.Mock, p.SecureSourceManager.Mock, p.NetworkConnectivity.Mock, p.Composer.Mock, p.CloudDeploy.Mock,
		p.Workflows.Mock, p.Scheduler.Mock, p.CloudTasks.Mock, p.BinaryAuthorization.Mock, p.ServiceDirectory.Mock,
		p.Dataform.Mock, p.APIGateway.Mock, p.DataCatalog.Mock, p.GKEBackup.Mock, p.GKEHub.Mock, p.DataFusion.Mock,
		p.Filestore.Mock, p.ArtifactRegistry.Mock, p.CloudBilling.Mock, p.ServiceNetworking.Mock, p.ServiceUsage.Mock,
		p.CloudAsset.Mock, p.ResourceIAM.Mock,
	}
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

// gcpRelationalDiscovery fans GCP's relational mocks (Cloud SQL instances and
// AlloyDB clusters) into a single resourcediscovery.RelationalDatabases
// adapter, since the engine exposes one relational slot per provider.
type gcpRelationalDiscovery struct {
	sql   *cloudsql.Mock
	alloy *alloydb.Mock
}

func (d gcpRelationalDiscovery) DiscoverDatabases(
	ctx context.Context,
) ([]resourcediscovery.DiscoveredDatabase, error) {
	out, err := (cloudSQLDiscovery{d.sql}).DiscoverDatabases(ctx)
	if err != nil {
		return nil, err
	}

	clusters, err := d.alloy.DescribeClusters(ctx, nil)
	if err != nil {
		return nil, err
	}

	for i := range clusters {
		out = append(out, resourcediscovery.DiscoveredDatabase{
			Name:   clusters[i].ID,
			Type:   resourcediscovery.TypeAlloyDBCluster,
			Region: d.alloy.Region(),
			ARN:    clusters[i].ARN,
			Tags:   clusters[i].Tags,
		})
	}

	return out, nil
}

// cloudSQLDiscovery adapts the Cloud SQL mock to the resourcediscovery
// RelationalDatabases capability, so instances surface in Cloud Asset Inventory.
type cloudSQLDiscovery struct{ m *cloudsql.Mock }

func (d cloudSQLDiscovery) DiscoverDatabases(
	ctx context.Context,
) ([]resourcediscovery.DiscoveredDatabase, error) {
	insts, err := d.m.DescribeInstances(ctx, nil)
	if err != nil {
		return nil, err
	}

	out := make([]resourcediscovery.DiscoveredDatabase, 0, len(insts))

	for i := range insts {
		out = append(out, resourcediscovery.DiscoveredDatabase{
			Name: insts[i].ID, Type: resourcediscovery.TypeSQLInstance,
			Region: insts[i].AvailabilityZone, ARN: insts[i].ARN, Tags: insts[i].Tags,
		})
	}

	return out, nil
}
