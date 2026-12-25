// Package gcp provides GCP mock provider factories.
package gcp

import (
	"context"
	"io"
	"maps"

	"github.com/stackshy/cloudemu/v2/config"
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
	privatecaprov "github.com/stackshy/cloudemu/v2/providers/gcp/privateca"
	"github.com/stackshy/cloudemu/v2/providers/gcp/pubsub"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	resourcemanagerprov "github.com/stackshy/cloudemu/v2/providers/gcp/resourcemanager"
	"github.com/stackshy/cloudemu/v2/providers/gcp/scheduler"
	"github.com/stackshy/cloudemu/v2/providers/gcp/secretmanager"
	securesourcemanagerprov "github.com/stackshy/cloudemu/v2/providers/gcp/securesourcemanager"
	"github.com/stackshy/cloudemu/v2/providers/gcp/servicedirectory"
	servicenetworkingprov "github.com/stackshy/cloudemu/v2/providers/gcp/servicenetworking"
	spannerprov "github.com/stackshy/cloudemu/v2/providers/gcp/spanner"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vertexai"
	"github.com/stackshy/cloudemu/v2/providers/gcp/vpc"
	vpcaccessprov "github.com/stackshy/cloudemu/v2/providers/gcp/vpcaccess"
	"github.com/stackshy/cloudemu/v2/providers/gcp/workflows"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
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

// Provider holds all GCP mock services.
type Provider struct {
	GCS                  *gcs.Mock                     `snapshot:"gcs"`
	GCE                  *compute.Mock                 `snapshot:"gce"`
	Firestore            *firestore.Mock               `snapshot:"firestore"`
	CloudFunctions       *cloudfunctions.Mock          `snapshot:"cloudfunctions"`
	CloudRun             *cloudrun.Mock                `snapshot:"cloudrun"`
	VPC                  *vpc.Mock                     `snapshot:"vpc"`
	CloudMonitoring      *monitoring.Mock              `snapshot:"cloudmonitoring"`
	IAM                  *iam.Mock                     `snapshot:"iam"`
	CloudDNS             *clouddns.Mock                `snapshot:"clouddns"`
	LB                   *loadbalancer.Mock            `snapshot:"lb"`
	PubSub               *pubsub.Mock                  `snapshot:"pubsub"`
	Memorystore          *memorystore.Mock             `snapshot:"memorystore"`
	SecretManager        *secretmanager.Mock           `snapshot:"secretmanager"`
	CloudLogging         *cloudlogging.Mock            `snapshot:"cloudlogging"`
	FCM                  *fcm.Mock                     `snapshot:"fcm"`
	ArtifactRegistry     *artifactregistry.Mock        `snapshot:"artifactregistry"`
	Eventarc             *eventarc.Mock                `snapshot:"eventarc"`
	Bigtable             *bigtable.Mock                `snapshot:"bigtable"`
	BigQuery             *bigquery.Mock                `snapshot:"bigquery"`
	CloudSQL             *cloudsql.Mock                `snapshot:"cloudsql"`
	AlloyDB              *alloydb.Mock                 `snapshot:"alloydb"`
	GKE                  *gke.Mock                     `snapshot:"gke"`
	VertexAI             *vertexai.Mock                `snapshot:"vertexai"`
	Spanner              *spannerprov.Mock             `snapshot:"spanner"`
	Dataproc             *dataproc.Mock                `snapshot:"dataproc"`
	Datastream           *datastream.Mock              `snapshot:"datastream"`
	CertificateManager   *certmanagerprov.Mock         `snapshot:"certificatemanager"`
	AccessContextManager *acmprov.Mock                 `snapshot:"accesscontextmanager"`
	PrivateCA            *privatecaprov.Mock           `snapshot:"privateca"`
	KMS                  *kmsprov.Mock                 `snapshot:"kms"`
	Dataplex             *dataplexprov.Mock            `snapshot:"dataplex"`
	Metastore            *metastoreprov.Mock           `snapshot:"metastore"`
	VPCAccess            *vpcaccessprov.Mock           `snapshot:"vpcaccess"`
	CloudIDS             *cloudidsprov.Mock            `snapshot:"cloudids"` //nolint:revive // renaming breaks library users
	ManagedKafka         *managedkafkaprov.Mock        `snapshot:"managedkafka"`
	BackupDR             *backupdrprov.Mock            `snapshot:"backupdr"`
	SecureSourceManager  *securesourcemanagerprov.Mock `snapshot:"securesourcemanager"`
	NetworkConnectivity  *networkconnectivity.Mock     `snapshot:"networkconnectivity"`
	Composer             *composer.Mock                `snapshot:"composer"`
	CloudDeploy          *clouddeploy.Mock             `snapshot:"clouddeploy"`
	Workflows            *workflows.Mock               `snapshot:"workflows"`
	Scheduler            *scheduler.Mock               `snapshot:"scheduler"`
	CloudTasks           *cloudtasks.Mock              `snapshot:"cloudtasks"`
	BinaryAuthorization  *binaryauthorization.Mock     `snapshot:"binaryauthorization"`
	ServiceDirectory     *servicedirectory.Mock        `snapshot:"servicedirectory"`
	Dataform             *dataform.Mock                `snapshot:"dataform"`
	APIGateway           *apigatewayprov.Mock          `snapshot:"apigateway"`
	DataCatalog          *datacatalog.Mock             `snapshot:"datacatalog"`
	GKEBackup            *gkebackupprov.Mock           `snapshot:"gkebackup"`
	GKEHub               *gkehubprov.Mock              `snapshot:"gkehub"`
	DataFusion           *datafusionprov.Mock          `snapshot:"datafusion"`
	Filestore            *filestoreprov.Mock           `snapshot:"filestore"`
	CloudBilling         *cloudbillingprov.Mock        `snapshot:"cloudbilling"`
	ServiceNetworking    *servicenetworkingprov.Mock   `snapshot:"servicenetworking"`
	// CloudAsset holds the Cloud Asset Inventory feeds; asset search reads
	// the other services through ResourceDiscovery.
	CloudAsset *cloudassetprov.Mock `snapshot:"cloudasset"`
	// ResourceIAM holds the getIamPolicy/setIamPolicy policies of resources
	// with no IAM model of their own (BigQuery, Spanner, Cloud DNS, ...).
	ResourceIAM *resourceiam.Mock `snapshot:"resourceiam"`
	// ResourceManager holds Cloud Resource Manager projects and their
	// operations.
	ResourceManager *resourcemanagerprov.Mock `snapshot:"resourcemanager"`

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

	// engineClosers holds any wired real engines that implement io.Closer, so
	// Close can cascade teardown to them. Empty for the in-memory default.
	engineClosers []io.Closer
}

// New creates a new GCP provider with all mock services.
func New(opts ...config.Option) *Provider {
	o := config.NewOptions(opts...)
	p := &Provider{
		GCS:                  gcs.New(o),
		GCE:                  compute.New(o),
		Firestore:            firestore.New(o),
		CloudFunctions:       cloudfunctions.New(o),
		CloudRun:             cloudrun.New(o),
		VPC:                  vpc.New(o),
		CloudMonitoring:      monitoring.New(o),
		IAM:                  iam.New(o),
		CloudDNS:             clouddns.New(o),
		LB:                   loadbalancer.New(o),
		PubSub:               pubsub.New(o),
		Memorystore:          memorystore.New(o),
		SecretManager:        secretmanager.New(o),
		CloudLogging:         cloudlogging.New(o),
		FCM:                  fcm.New(o),
		ArtifactRegistry:     artifactregistry.New(o),
		Eventarc:             eventarc.New(o),
		Bigtable:             bigtable.New(o),
		BigQuery:             bigquery.New(o),
		CloudSQL:             cloudsql.New(o),
		AlloyDB:              alloydb.New(o),
		GKE:                  gke.New(o),
		VertexAI:             vertexai.New(o),
		Spanner:              spannerprov.New(o),
		Dataproc:             dataproc.New(o),
		Datastream:           datastream.New(o),
		CertificateManager:   certmanagerprov.New(o),
		AccessContextManager: acmprov.New(o),
		PrivateCA:            privatecaprov.New(o),
		KMS:                  kmsprov.New(o),
		Dataplex:             dataplexprov.New(o),
		Metastore:            metastoreprov.New(o),
		VPCAccess:            vpcaccessprov.New(o),
		CloudIDS:             cloudidsprov.New(o),
		ManagedKafka:         managedkafkaprov.New(o),
		BackupDR:             backupdrprov.New(o),
		SecureSourceManager:  securesourcemanagerprov.New(o),
		NetworkConnectivity:  networkconnectivity.New(o),
		Composer:             composer.New(o),
		CloudDeploy:          clouddeploy.New(o),
		Workflows:            workflows.New(o),
		Scheduler:            scheduler.New(o),
		CloudTasks:           cloudtasks.New(o),
		BinaryAuthorization:  binaryauthorization.New(o),
		ServiceDirectory:     servicedirectory.New(o),
		Dataform:             dataform.New(o),
		APIGateway:           apigatewayprov.New(o),
		DataCatalog:          datacatalog.New(o),
		GKEBackup:            gkebackupprov.New(o),
		GKEHub:               gkehubprov.New(o),
		DataFusion:           datafusionprov.New(o),
		Filestore:            filestoreprov.New(o),
		CloudBilling:         cloudbillingprov.New(),
		ServiceNetworking:    servicenetworkingprov.New(),
		CloudAsset:           cloudassetprov.New(),
		ResourceIAM:          resourceiam.New(),
		ResourceManager:      resourcemanagerprov.New(),
		ProjectID:            o.ProjectID,
		Region:               o.Region,
		Clock:                o.Clock,
		EnforceAuth:          o.EnforceAuth,
	}
	p.ResourceManager.SetClock(o.Clock)
	p.NetworkConnectivity.SetProjectNumberResolver(p.ResourceManager.IDForNumber)
	p.GCE.SetMonitoring(p.CloudMonitoring)
	// Instances and internal forwarding rules lease their IPs in the VPC's
	// subnetworks, the same store internal addresses lease from.
	p.GCE.SetSubnetIPs(p.VPC)
	p.LB.SetSubnetIPs(p.VPC)
	p.GCS.SetMonitoring(p.CloudMonitoring)
	p.Firestore.SetMonitoring(p.CloudMonitoring)
	p.CloudFunctions.SetMonitoring(p.CloudMonitoring)
	// Cloud Functions invocations write execution logs (and captured stdout/
	// stderr on the real-engine path) to Cloud Logging.
	p.CloudFunctions.SetLogSink(p.CloudLogging)
	p.PubSub.SetMonitoring(p.CloudMonitoring)
	p.Memorystore.SetMonitoring(p.CloudMonitoring)
	p.Memorystore.SetStorage(p.GCS)
	p.CloudLogging.SetMonitoring(p.CloudMonitoring)
	p.CloudLogging.SetProjectNumbers(func(project string) string { return p.ResourceManager.Get(project).Number })
	p.FCM.SetMonitoring(p.CloudMonitoring)
	p.ArtifactRegistry.SetMonitoring(p.CloudMonitoring)
	p.Eventarc.SetMonitoring(p.CloudMonitoring)
	// Eventarc -> destinations: a matching published event fires the trigger's
	// Cloud Function (in-process Invoke) or Cloud Run service (HTTP delivery at
	// the service URL), mirroring the Pub/Sub -> Cloud Functions wiring.
	p.Eventarc.SetFunctionInvoker(p.CloudFunctions)
	p.Eventarc.SetCloudRunInvoker(p.CloudRun)
	p.CloudRun.SetSecretSource(p.SecretManager)
	// A 2nd gen function is served by a Cloud Run service of its own, so a
	// request to that service runs the function.
	p.CloudRun.SetFunctionInvoker(p.CloudFunctions)
	p.CloudSQL.SetMonitoring(p.CloudMonitoring)
	p.AlloyDB.SetMonitoring(p.CloudMonitoring)
	p.GKE.SetMonitoring(p.CloudMonitoring)
	p.VertexAI.SetMonitoring(p.CloudMonitoring)

	p.ResourceDiscovery = resourcediscovery.New(
		resourcediscovery.ProviderGCP, o.ProjectID, o.Region,
		&resourcediscovery.Drivers{
			Compute:      p.GCE,
			Networking:   p.VPC,
			Storage:      p.GCS,
			Database:     p.Firestore,
			Serverless:   p.CloudFunctions,
			Kubernetes:   gkeDiscovery{p.GKE},
			RelationalDB: gcpRelationalDiscovery{sql: p.CloudSQL, alloy: p.AlloyDB},
			Secrets:      p.SecretManager,
			ContainerReg: p.ArtifactRegistry,
			MessageQueue: p.PubSub,
			Notification: p.FCM,
			DNS:          p.CloudDNS,
			Logging:      p.CloudLogging,
			Cache:        p.Memorystore,
			LoadBalancer: p.LB,
			Monitoring:   p.CloudMonitoring,
			IAM:          p.IAM,
			Extra: []resourcediscovery.GenericResources{
				vertexDiscovery{p.VertexAI},
			},
		},
	)

	p.engineClosers = o.EngineClosers()

	return p
}

// Tickables returns the services that do time-driven work. The serve
// background ticker calls each one on its interval. New time-driven services
// register here.
func (p *Provider) Tickables() []config.Tickable {
	return []config.Tickable{p.CloudMonitoring, p.PubSub}
}

// Close stops the background work of every service (found by
// lifecycle.Discover, like the snapshot services) and then tears down any real
// engines wired in via config.With<X>Engine. A reset, a restore and shutdown
// call it on the provider they replace, so no delivery, drain or session of
// the old state keeps running. It is safe to call more than once.
func (p *Provider) Close() error {
	return lifecycle.CloseAll(append(lifecycle.Discover(p), p.engineClosers...)...)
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
