package gcproles

import (
	"sort"
	"strings"
)

// serviceNames are the service prefixes of Google Cloud IAM permissions. A
// permission outside the role catalog is valid when its service is one of these.
const serviceNames = `accessapproval accesscontextmanager actions advisorynotifications aiplatform alloydb analyticshub apigateway
apigee apigeeconnect apikeys appengine apphub artifactregistry assuredworkloads automl backupdr
baremetalsolution batch beyondcorp bigquery bigquerymigration bigtable billing binaryauthorization
blockchainnodeengine certificatemanager chat chronicle cloudasset cloudbuild cloudcommerceconsumerprocurement
cloudconfig clouddebugger clouddeploy cloudfunctions cloudiot cloudjobdiscovery cloudkms cloudmessaging
cloudnotifications cloudprivatecatalog cloudprofiler cloudquotas cloudscheduler cloudsecurityscanner cloudsql
cloudsupport cloudtasks cloudtestservice cloudtrace cloudtranslate composer compute connectors
consumerprocurement contactcenteraiplatform contactcenterinsights container containeranalysis
containerregistry contentwarehouse datacatalog dataconnectors dataflow dataform datafusion datalabeling
datalineage datamigration datapipelines dataplex dataproc dataprocessing datastore datastream
deploymentmanager developerconnect dialogflow discoveryengine dlp dns documentai domains earthengine
edgecontainer edgenetwork endpoints errorreporting essentialcontacts eventarc file firebase firebaseabt
firebaseappcheck firebaseappdistro firebaseauth firebasecrashlytics firebasedatabase firebasedynamiclinks
firebaseextensions firebasehosting firebaseinappmessaging firebaseml firebasenotifications firebaseperformance
firebasepredictions firebaserules firebasestorage firestore gkebackup gkehub gkemulticloud gkeonprem
healthcare iam iap identityplatform identitytoolkit ids integrations issuerswitch krmapihosting lifesciences
livestream logging looker managedidentities managedkafka manufacturingdataengine marketplacesolutions
mediaasset memcache memorystore metastore migrationcenter ml monitoring netapp networkconnectivity
networkmanagement networksecurity networkservices notebooks ondemandscanning opsconfigmonitoring orgpolicy
osconfig oslogin parallelstore policyanalyzer policysimulator privateca privilegedaccessmanager
progressiveprofiling publicca pubsub pubsublite recaptchaenterprise recommender redis remotebuildexecution
resourcemanager resourcesettings retail run runtimeconfig securedlandingzone securesourcemanager
securitycenter securitycentermanagement servicebroker serviceconsumermanagement servicedirectory
servicemanagement servicenetworking serviceusage source spanner speech storage storageinsights storagetransfer
stream subscribewithgoogle tpu trafficdirector transcoder translationhub videostitcher visionai vmmigration
vmwareengine vpcaccess websecurityscanner workflows workloadcertificate workstations`

type rawRole struct {
	name, title, description, perms string
}

//nolint:gochecknoglobals // static catalog data
var rawRoles = []rawRole{
	{"roles/owner", "Owner", "Full access to most Google Cloud resources.",
		"resourcemanager.projects.get resourcemanager.projects.list resourcemanager.projects.getIamPolicy " +
			"resourcemanager.projects.setIamPolicy resourcemanager.projects.delete resourcemanager.projects.update " +
			"iam.roles.create iam.roles.delete iam.roles.get iam.roles.list iam.roles.undelete iam.roles.update " +
			"iam.serviceAccounts.actAs iam.serviceAccounts.create iam.serviceAccounts.delete iam.serviceAccounts.get " +
			"iam.serviceAccounts.list iam.serviceAccounts.update iam.serviceAccountKeys.create iam.serviceAccountKeys.delete " +
			"iam.serviceAccountKeys.get iam.serviceAccountKeys.list " + editorPerms + " " + viewerPerms},
	{"roles/editor", "Editor", "Edit access to most Google Cloud resources.", editorPerms + " " + viewerPerms},
	{"roles/viewer", "Viewer", "Read access to most Google Cloud resources.", viewerPerms},
	{"roles/browser", "Browser", "Read access to browse the hierarchy of a project.",
		"resourcemanager.folders.get resourcemanager.folders.list resourcemanager.projects.get resourcemanager.projects.list"},
	{"roles/storage.admin", "Storage Admin", "Full control of GCS resources.",
		"storage.buckets.create storage.buckets.delete storage.buckets.get storage.buckets.getIamPolicy storage.buckets.list " +
			"storage.buckets.setIamPolicy storage.buckets.update " + objectAdminPerms},
	{"roles/storage.objectAdmin", "Storage Object Admin", "Full control of GCS objects.", objectAdminPerms},
	{"roles/storage.objectViewer", "Storage Object Viewer", "Read access to GCS objects.",
		"storage.objects.get storage.objects.list"},
	{"roles/storage.objectCreator", "Storage Object Creator", "Access to create objects in GCS.", "storage.objects.create"},
	{"roles/compute.admin", "Compute Admin", "Full control of all Compute Engine resources.",
		"compute.instances.create compute.instances.delete compute.instances.get compute.instances.list compute.instances.reset " +
			"compute.instances.setMetadata compute.instances.start compute.instances.stop compute.instances.update " +
			"compute.disks.create compute.disks.delete compute.disks.get compute.disks.list " +
			"compute.networks.create compute.networks.delete compute.networks.get compute.networks.list " +
			"compute.subnetworks.create compute.subnetworks.delete compute.subnetworks.get compute.subnetworks.list " +
			"compute.firewalls.create compute.firewalls.delete compute.firewalls.get compute.firewalls.list compute.firewalls.update"},
	{"roles/compute.instanceAdmin.v1", "Compute Instance Admin (v1)", "Full control of Compute Engine instances.",
		"compute.instances.create compute.instances.delete compute.instances.get compute.instances.list compute.instances.reset " +
			"compute.instances.setMetadata compute.instances.start compute.instances.stop compute.instances.update " +
			"compute.disks.create compute.disks.get compute.disks.list"},
	{"roles/compute.networkAdmin", "Compute Network Admin", "Full control of Compute Engine networking resources.",
		"compute.networks.create compute.networks.delete compute.networks.get compute.networks.list " +
			"compute.subnetworks.create compute.subnetworks.delete compute.subnetworks.get compute.subnetworks.list " +
			"compute.firewalls.get compute.firewalls.list"},
	{"roles/compute.viewer", "Compute Viewer", "Read-only access to Compute Engine resources.",
		"compute.instances.get compute.instances.list compute.disks.get compute.disks.list compute.networks.get " +
			"compute.networks.list compute.subnetworks.get compute.subnetworks.list compute.firewalls.get compute.firewalls.list"},
	{"roles/iam.serviceAccountUser", "Service Account User", "Run operations as the service account.",
		"iam.serviceAccounts.actAs iam.serviceAccounts.get iam.serviceAccounts.list"},
	{"roles/iam.serviceAccountTokenCreator", "Service Account Token Creator", "Impersonate service accounts.",
		"iam.serviceAccounts.getAccessToken iam.serviceAccounts.getOpenIdToken iam.serviceAccounts.implicitDelegation " +
			"iam.serviceAccounts.signBlob iam.serviceAccounts.signJwt"},
	{"roles/iam.serviceAccountAdmin", "Service Account Admin", "Create and manage service accounts.",
		"iam.serviceAccounts.create iam.serviceAccounts.delete iam.serviceAccounts.get iam.serviceAccounts.getIamPolicy " +
			"iam.serviceAccounts.list iam.serviceAccounts.setIamPolicy iam.serviceAccounts.undelete iam.serviceAccounts.update"},
	{"roles/iam.serviceAccountKeyAdmin", "Service Account Key Admin", "Create and manage service account keys.",
		"iam.serviceAccountKeys.create iam.serviceAccountKeys.delete iam.serviceAccountKeys.get iam.serviceAccountKeys.list " +
			"iam.serviceAccounts.get iam.serviceAccounts.list"},
	{"roles/iam.roleAdmin", "Role Administrator", "Create and manage custom roles.",
		"iam.roles.create iam.roles.delete iam.roles.get iam.roles.list iam.roles.undelete iam.roles.update"},
	{"roles/iam.roleViewer", "Role Viewer", "Read access to all custom roles.", "iam.roles.get iam.roles.list"},
	{"roles/pubsub.admin", "Pub/Sub Admin", "Full control of Pub/Sub resources.",
		"pubsub.topics.create pubsub.topics.delete pubsub.topics.get pubsub.topics.list pubsub.topics.publish pubsub.topics.update " +
			"pubsub.subscriptions.consume pubsub.subscriptions.create pubsub.subscriptions.delete pubsub.subscriptions.get " +
			"pubsub.subscriptions.list pubsub.subscriptions.update"},
	{"roles/pubsub.publisher", "Pub/Sub Publisher", "Publish messages to topics.", "pubsub.topics.publish"},
	{"roles/pubsub.subscriber", "Pub/Sub Subscriber", "Consume messages from subscriptions.",
		"pubsub.subscriptions.consume pubsub.subscriptions.get pubsub.subscriptions.list"},
	{"roles/pubsub.viewer", "Pub/Sub Viewer", "Read access to Pub/Sub resources.",
		"pubsub.topics.get pubsub.topics.list pubsub.subscriptions.get pubsub.subscriptions.list"},
	{"roles/secretmanager.admin", "Secret Manager Admin", "Full access to Secret Manager.",
		"secretmanager.secrets.create secretmanager.secrets.delete secretmanager.secrets.get secretmanager.secrets.list " +
			"secretmanager.secrets.update secretmanager.versions.access secretmanager.versions.add secretmanager.versions.get " +
			"secretmanager.versions.list"},
	{"roles/secretmanager.secretAccessor", "Secret Manager Secret Accessor", "Access secret payloads.",
		"secretmanager.versions.access"},
	{"roles/cloudsql.admin", "Cloud SQL Admin", "Full control of Cloud SQL resources.",
		"cloudsql.instances.create cloudsql.instances.delete cloudsql.instances.get cloudsql.instances.list " +
			"cloudsql.instances.update cloudsql.databases.create cloudsql.databases.delete cloudsql.databases.get cloudsql.databases.list"},
	{"roles/cloudsql.client", "Cloud SQL Client", "Connectivity access to Cloud SQL instances.",
		"cloudsql.instances.connect cloudsql.instances.get"},
	{"roles/logging.logWriter", "Logs Writer", "Write log entries.", "logging.logEntries.create"},
	{"roles/logging.viewer", "Logs Viewer", "Read access to logs.", "logging.logEntries.list logging.logs.list"},
	{"roles/monitoring.viewer", "Monitoring Viewer", "Read access to monitoring data.",
		"monitoring.alertPolicies.get monitoring.alertPolicies.list monitoring.metricDescriptors.get " +
			"monitoring.metricDescriptors.list monitoring.timeSeries.list"},
	{"roles/bigquery.dataViewer", "BigQuery Data Viewer", "Read access to BigQuery data.",
		"bigquery.datasets.get bigquery.tables.get bigquery.tables.getData bigquery.tables.list"},
	{"roles/bigquery.dataEditor", "BigQuery Data Editor", "Edit access to BigQuery data.",
		"bigquery.datasets.get bigquery.tables.create bigquery.tables.delete bigquery.tables.get bigquery.tables.getData " +
			"bigquery.tables.list bigquery.tables.update bigquery.tables.updateData"},
	{"roles/bigquery.jobUser", "BigQuery Job User", "Run BigQuery jobs.", "bigquery.jobs.create"},
	{"roles/container.admin", "Kubernetes Engine Admin", "Full management of GKE clusters.",
		"container.clusters.create container.clusters.delete container.clusters.get container.clusters.list container.clusters.update"},
	{"roles/container.developer", "Kubernetes Engine Developer", "Access to Kubernetes API objects inside clusters.",
		"container.clusters.get container.clusters.list container.pods.create container.pods.delete container.pods.get " +
			"container.pods.list"},
	{"roles/run.invoker", "Cloud Run Invoker", "Invoke Cloud Run services.", "run.routes.invoke"},
	{"roles/run.admin", "Cloud Run Admin", "Full control of Cloud Run resources.",
		"run.services.create run.services.delete run.services.get run.services.list run.services.update run.routes.invoke"},
	{"roles/cloudfunctions.invoker", "Cloud Functions Invoker", "Invoke functions.", "cloudfunctions.functions.invoke"},
	{"roles/cloudfunctions.admin", "Cloud Functions Admin", "Full control of functions.",
		"cloudfunctions.functions.create cloudfunctions.functions.delete cloudfunctions.functions.get " +
			"cloudfunctions.functions.invoke cloudfunctions.functions.list cloudfunctions.functions.update"},
	{"roles/cloudkms.cryptoKeyEncrypterDecrypter", "Cloud KMS CryptoKey Encrypter/Decrypter", "Use keys to encrypt and decrypt.",
		"cloudkms.cryptoKeyVersions.useToDecrypt cloudkms.cryptoKeyVersions.useToEncrypt"},
}

const (
	viewerPerms = "resourcemanager.projects.get resourcemanager.projects.list storage.buckets.get storage.buckets.list " +
		"storage.objects.get storage.objects.list compute.instances.get compute.instances.list compute.disks.get " +
		"compute.disks.list compute.networks.get compute.networks.list pubsub.topics.get pubsub.topics.list " +
		"pubsub.subscriptions.get pubsub.subscriptions.list logging.logEntries.list monitoring.timeSeries.list " +
		"bigquery.datasets.get bigquery.tables.get bigquery.tables.list iam.roles.get iam.roles.list " +
		"iam.serviceAccounts.get iam.serviceAccounts.list"
	editorPerms = "storage.buckets.create storage.buckets.delete storage.buckets.update storage.objects.create " +
		"storage.objects.delete storage.objects.update compute.instances.create compute.instances.delete " +
		"compute.instances.start compute.instances.stop compute.instances.update pubsub.topics.create " +
		"pubsub.topics.delete pubsub.topics.publish pubsub.topics.update pubsub.subscriptions.consume " +
		"pubsub.subscriptions.create pubsub.subscriptions.delete logging.logEntries.create bigquery.jobs.create " +
		"bigquery.tables.create bigquery.tables.delete bigquery.tables.update"
	objectAdminPerms = "storage.objects.create storage.objects.delete storage.objects.get storage.objects.getIamPolicy " +
		"storage.objects.list storage.objects.setIamPolicy storage.objects.update"
)

func buildRoles() map[string]Role {
	out := make(map[string]Role, len(rawRoles))

	for _, r := range rawRoles {
		seen := map[string]bool{}
		perms := []string{}

		for _, p := range strings.Fields(r.perms) {
			if seen[p] {
				continue
			}

			seen[p] = true

			perms = append(perms, p)
		}

		sort.Strings(perms)
		out[r.name] = Role{Name: r.name, Title: r.title, Description: r.description, Stage: StageGA, Permissions: perms}
	}

	return out
}
