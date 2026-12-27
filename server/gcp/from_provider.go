package gcp

import (
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/server"
)

// DriversFrom maps a fully-constructed GCP provider onto a Drivers bundle,
// wiring every service handler the standalone server can expose. It lets a
// standalone binary go from a provider to a running server without
// hand-mapping each field.
func DriversFrom(p *gcpprovider.Provider) Drivers {
	return Drivers{
		Compute:              p.GCE,
		Storage:              p.GCS,
		Firestore:            p.Firestore,
		Networking:           p.VPC,
		Monitoring:           p.CloudMonitoring,
		CloudFunctions:       p.CloudFunctions,
		CloudRun:             p.CloudRun,
		PubSub:               p.PubSub,
		Bigtable:             p.Bigtable,
		BigQuery:             p.BigQuery,
		CloudSQL:             p.CloudSQL,
		Spanner:              p.Spanner,
		Dataproc:             p.Dataproc,
		Datastream:           p.Datastream,
		CertificateManager:   p.CertificateManager,
		AccessContextManager: p.AccessContextManager,
		PrivateCA:            p.PrivateCA,
		KMS:                  p.KMS,
		GKEBackup:            p.GKEBackup,
		GKEHub:               p.GKEHub,
		DataFusion:           p.DataFusion,
		Dataplex:             p.Dataplex,
		Metastore:            p.Metastore,
		VPCAccess:            p.VPCAccess,
		CloudIDS:             p.CloudIDS,
		ManagedKafka:         p.ManagedKafka,
		BackupDR:             p.BackupDR,
		SecureSourceManager:  p.SecureSourceManager,
		NetworkConnectivity:  p.NetworkConnectivity,
		Composer:             p.Composer,
		CloudDeploy:          p.CloudDeploy,
		Workflows:            p.Workflows,
		ServiceDirectory:     p.ServiceDirectory,
		Dataform:             p.Dataform,
		APIGateway:           p.APIGateway,
		DataCatalog:          p.DataCatalog,
		GKE:                  p.GKE,
		VertexAI:             p.VertexAI,
		IAM:                  p.IAM,
		ArtifactRegistry:     p.ArtifactRegistry,
		CloudDNS:             p.CloudDNS,
		LB:                   p.LB,
		CloudLogging:         p.CloudLogging,
		SecretManager:        p.SecretManager,
		Eventarc:             p.Eventarc,
		Memorystore:          p.Memorystore,
		Scheduler:            p.Scheduler,
		CloudTasks:           p.CloudTasks,
		BinaryAuthorization:  p.BinaryAuthorization,
		FCM:                  p.FCM,
		// K8sAPI is left nil; injected by the caller when a shared cluster is desired.
		K8sAPI: nil,
		// AlloyDB shares the clusters paths with GKE and Managed Kafka; the
		// handlers split them by hint, path shape and ownership.
		AlloyDB:           p.AlloyDB,
		ResourceDiscovery: p.ResourceDiscovery,
		CloudAsset:        p.CloudAsset,
		Filestore:         p.Filestore,
		CloudBilling:      p.CloudBilling,
		OAuth:             p.OAuth,
		ServiceNetworking: p.ServiceNetworking,
		ServiceUsage:      p.ServiceUsage,
		Operations:        p.Operations,
		ResourceIAM:       p.ResourceIAM,
		ResourceManager:   p.ResourceManager,
		ProjectID:         p.ProjectID,
		Clock:             p.Clock,
		EnforceAuth:       p.EnforceAuth,
	}
}

// NewFromProvider builds a GCP server from a fully-constructed provider.
func NewFromProvider(p *gcpprovider.Provider) *server.Server {
	return New(DriversFrom(p))
}

// DriversFromWithAlloyDB is like DriversFrom but leaves GKE out, so every
// clusters path is AlloyDB's.
//
// Deprecated: DriversFrom mounts AlloyDB beside GKE.
func DriversFromWithAlloyDB(p *gcpprovider.Provider) Drivers {
	d := DriversFrom(p)
	d.AlloyDB = p.AlloyDB
	d.GKE = nil

	return d
}
