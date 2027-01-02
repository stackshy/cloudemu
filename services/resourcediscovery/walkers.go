package resourcediscovery

import (
	"context"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	loggingdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Provider name constants used for routing per-provider ARN construction.
const (
	ProviderAWS   = "aws"
	ProviderAzure = "azure"
	ProviderGCP   = "gcp"
	ProviderOCI   = "oci"
)

// Service name constants embedded in Resource.Service. These are the
// portable-API service identifiers, not provider-specific names. Callers
// translate to per-provider service names at the SDK boundary.
const (
	ServiceCompute      = "compute"
	ServiceNetworking   = "networking"
	ServiceStorage      = "storage"
	ServiceDatabase     = "database"
	ServiceServerless   = "serverless"
	ServiceDatabricks   = "databricks"
	ServiceKubernetes   = "kubernetes"
	ServiceRelationalDB = "relationaldb"
	// ServiceAppService buckets App Service plans (Azure serverfarms). They are
	// not serverless: they carry a provisioned SKU/tier, so they get their own
	// discriminator rather than sharing ServiceServerless with Functions.
	ServiceAppService = "appservice"
	ServiceSecrets    = "secrets"
	ServiceContainer  = "containerregistry"
	ServiceQueue      = "messagequeue"
	ServiceNotif      = "notification"
	ServiceDNS        = "dns"
	ServiceLogging    = "logging"
	ServiceCache      = "cache"
	ServiceLB         = "loadbalancer"
	ServiceMonitoring = "monitoring"
	ServiceIAM        = "iam"
	ServiceRedshift   = "redshift"
	ServiceSageMaker  = "sagemaker"
	ServiceVertexAI   = "aiplatform"
	ServiceAzureML    = "machinelearningservices"
	ServiceCognitive  = "cognitiveservices"
	// ServiceContainerApps buckets Azure Container Apps resources: managed
	// environments and the apps and jobs that run in them (Microsoft.App).
	ServiceContainerApps = "containerapps"
	// ServiceLoadTesting buckets Azure Load Testing resources
	// (Microsoft.LoadTestService/loadTests).
	ServiceLoadTesting = "loadtesting"
	// ServiceSignalR buckets Azure SignalR Service resources
	// (Microsoft.SignalRService/signalR).
	ServiceSignalR = "signalr"
	// ServiceOpenShift buckets Azure Red Hat OpenShift clusters
	// (Microsoft.RedHatOpenShift/openShiftClusters).
	ServiceOpenShift = "openshift"
	// ServiceWebPubSub buckets Azure Web PubSub Service resources
	// (Microsoft.SignalRService/webPubSub).
	ServiceWebPubSub = "webpubsub"
	// ServiceCommunication buckets Azure Communication Services resources
	// (Microsoft.Communication/communicationServices).
	ServiceCommunication = "communication"
	// ServiceDigitalTwins buckets Azure Digital Twins resources
	// (Microsoft.DigitalTwins/digitalTwinsInstances).
	ServiceDigitalTwins = "digitaltwins"
	// ServiceManagedGrafana buckets Azure Managed Grafana resources
	// (Microsoft.Dashboard/grafana).
	ServiceManagedGrafana = "managedgrafana"
	// ServiceDevCenter buckets Azure Dev Center resources
	// (Microsoft.DevCenter/devcenters).
	ServiceDevCenter = "devcenter"
	// ServicePurview buckets Microsoft Purview resources
	// (Microsoft.Purview/accounts).
	ServicePurview = "purview"
	// ServiceChaosStudio buckets Azure Chaos Studio resources
	// (Microsoft.Chaos/experiments).
	ServiceChaosStudio = "chaosstudio"
	// ServiceElasticSan buckets Azure Elastic SAN resources
	// (Microsoft.ElasticSan/elasticSans).
	ServiceElasticSan = "elasticsan"
	// ServiceManagedLustre buckets Azure Managed Lustre resources
	// (Microsoft.StorageCache/amlFilesystems).
	ServiceManagedLustre = "managedlustre"
	// ServiceAppConfiguration buckets Azure App Configuration resources
	// (Microsoft.AppConfiguration/configurationStores).
	ServiceAppConfiguration = "appconfiguration"
	// ServiceRedisEnterprise buckets Azure Redis Enterprise resources
	// (Microsoft.Cache/redisEnterprise).
	ServiceRedisEnterprise = "redisenterprise"
	// ServiceHealthcareApis buckets Azure Health Data Services resources
	// (Microsoft.HealthcareApis/workspaces).
	ServiceHealthcareApis = "healthcareapis"
	// ServiceMongoCluster buckets Azure Cosmos DB for MongoDB (vCore) resources
	// (Microsoft.DocumentDB/mongoClusters).
	ServiceMongoCluster = "mongocluster"
	// ServiceBatch buckets Azure Batch resources (Microsoft.Batch/batchAccounts).
	ServiceBatch = "batch"
	// ServiceStreamAnalytics buckets Azure Stream Analytics resources
	// (Microsoft.StreamAnalytics/streamingjobs).
	ServiceStreamAnalytics = "streamanalytics"
	// ServiceRecoveryServices buckets Azure Recovery Services resources
	// (Microsoft.RecoveryServices/vaults).
	ServiceRecoveryServices = "recoveryservices"
	// ServiceIoTHub buckets Azure IoT Hub resources
	// (Microsoft.Devices/IotHubs).
	ServiceIoTHub = "iothub"
	// ServiceAPIManagement buckets Azure API Management resources
	// (Microsoft.ApiManagement/service).
	ServiceAPIManagement = "apimanagement"
	// ServiceLogic buckets Azure Logic Apps resources
	// (Microsoft.Logic/workflows).
	ServiceLogic = "logic"
)

// Resource type constants emitted by the walkers.
const (
	TypeInstance          = "Instance"
	TypeVolume            = "Volume"
	TypeSnapshot          = "Snapshot"
	TypeVPC               = "VPC"
	TypeSubnet            = "Subnet"
	TypeSecurityGroup     = "SecurityGroup"
	TypeNetworkIface      = "NetworkInterface"
	TypeElasticIP         = "ElasticIP"
	TypeBucket            = "Bucket"
	TypeTable             = "Table"
	TypeFunction          = "Function"
	TypeWorkspace         = "Workspace"
	TypeCluster           = "Cluster"
	TypeNodeGroup         = "NodeGroup"
	TypeDBInstance        = "DBInstance"
	TypeDBCluster         = "DBCluster"
	TypeDBSnapshot        = "DBSnapshot"
	TypeDBProxy           = "DBProxy"
	TypeScaleSet          = "ScaleSet"
	TypeAppServicePlan    = "AppServicePlan"
	TypeSecret            = "Secret"
	TypeVault             = "Vault"
	TypeRepository        = "Repository"
	TypeRegistry          = "Registry"
	TypeQueue             = "Queue"
	TypeTopic             = "Topic"
	TypeZone              = "Zone"
	TypeLogGroup          = "LogGroup"
	TypeCacheCluster      = "CacheCluster"
	TypeLoadBalancer      = "LoadBalancer"
	TypeAlarm             = "Alarm"
	TypeUser              = "User"
	TypeRole              = "Role"
	TypePolicy            = "Policy"
	TypeGroup             = "Group"
	TypeNATGateway        = "NatGateway"
	TypeInternetGateway   = "InternetGateway"
	TypePeeringConnection = "PeeringConnection"
	TypeRouteTable        = "RouteTable"
	TypeAppSecurityGroup  = "ApplicationSecurityGroup"
	TypePublicIPPrefix    = "PublicIPPrefix"
	TypeModel             = "Model"
	TypeEndpoint          = "Endpoint"
	TypeNotebookInstance  = "NotebookInstance"
	TypeEndpointConfig    = "EndpointConfig"
	TypeModelPackageGroup = "ModelPackageGroup"
	TypePipeline          = "Pipeline"
	TypeFeatureGroup      = "FeatureGroup"
	TypeMLCluster         = "MLCluster"
	TypeMLProject         = "MLProject"
	TypeMonitoringSched   = "MonitoringSchedule"
	TypeMLImage           = "MLImage"
	TypeWorkteam          = "Workteam"
	TypeDataset           = "Dataset"
	TypeAccount           = "Account"
)

// TypeUserAssignedIdentity is the portable type for an Azure user-assigned
// managed identity (Microsoft.ManagedIdentity/userAssignedIdentities). It sits
// under ServiceIAM, distinct from TypeUser (Azure AD / IAM users). Kept in its
// own block so its longer name does not reflow the alignment above.
const TypeUserAssignedIdentity = "UserAssignedIdentity"

// TypeSQLVirtualMachine is the portable type for an Azure SQL virtual machine
// (Microsoft.SqlVirtualMachine/sqlVirtualMachines): a management overlay on a
// paired compute VM of the same name/resource group. It sits under
// ServiceCompute and is synthesized in the compute walker from a VM opted in via
// the cloudemu:sqlvm tag, so it needs no stored state and no driver capability.
const TypeSQLVirtualMachine = "SqlVirtualMachine"

// Azure compute placement and encryption resources
// (Microsoft.Compute/proximityPlacementGroups and diskEncryptionSets), emitted
// under ServiceCompute by the provider adapter.
const (
	TypeProximityPlacementGroup = "ProximityPlacementGroup"
	TypeDiskEncryptionSet       = "DiskEncryptionSet"
)

// Azure dedicated hosts, capacity reservations and Compute Gallery resources
// (Microsoft.Compute/hostGroups, capacityReservationGroups and galleries, with
// their children), emitted under ServiceCompute by the provider adapter.
const (
	TypeDedicatedHostGroup       = "DedicatedHostGroup"
	TypeDedicatedHost            = "DedicatedHost"
	TypeCapacityReservationGroup = "CapacityReservationGroup"
	TypeCapacityReservation      = "CapacityReservation"
	TypeGallery                  = "Gallery"
	TypeGalleryImage             = "GalleryImage"
	TypeGalleryImageVersion      = "GalleryImageVersion"
)

// Container Apps portable types (ServiceContainerApps). ManagedEnvironment is the
// isolation boundary; apps and jobs run in it. All are Azure-only, so they
// live in their own block rather than reflowing the shared type table above.
const (
	TypeManagedEnvironment = "ManagedEnvironment"
	TypeContainerApp       = "ContainerApp"
	TypeContainerAppJob    = "ContainerAppJob"
)

// TypeLoadTest is the portable type for an Azure Load Testing resource
// (Microsoft.LoadTestService/loadTests). Azure-only, so it lives in its own line.
const TypeLoadTest = "LoadTest"

// TypeSignalR is the portable type for an Azure SignalR Service resource
// (Microsoft.SignalRService/signalR). Azure-only, so it lives in its own line.
const TypeSignalR = "SignalR"

// TypeOpenShiftCluster is the portable type for an Azure Red Hat OpenShift
// cluster (Microsoft.RedHatOpenShift/openShiftClusters). Azure-only, so it lives
// in its own line.
const TypeOpenShiftCluster = "OpenShiftCluster"

// TypeWebPubSub is the portable type for an Azure Web PubSub Service resource
// (Microsoft.SignalRService/webPubSub). Azure-only, so it lives in its own line.
const TypeWebPubSub = "WebPubSub"

// TypeCommunicationService is the portable type for an Azure Communication
// Services resource (Microsoft.Communication/communicationServices). Azure-only,
// so it lives in its own line.
const TypeCommunicationService = "CommunicationService"

// TypeDigitalTwinsInstance is the portable type for an Azure Digital Twins
// instance (Microsoft.DigitalTwins/digitalTwinsInstances). Azure-only, so it
// lives in its own line.
const TypeDigitalTwinsInstance = "DigitalTwinsInstance"

// TypeGrafana is the portable type for an Azure Managed Grafana resource
// (Microsoft.Dashboard/grafana). Azure-only, so it lives in its own line.
const TypeGrafana = "Grafana"

// TypeDevCenter is the portable type for an Azure Dev Center resource
// (Microsoft.DevCenter/devcenters). Azure-only, so it lives in its own line.
const TypeDevCenter = "DevCenter"

// TypePurviewAccount is the portable type for a Microsoft Purview resource
// (Microsoft.Purview/accounts). Azure-only, so it lives in its own line.
const TypePurviewAccount = "Account"

// TypeChaosExperiment is the portable type for an Azure Chaos Studio resource
// (Microsoft.Chaos/experiments). Azure-only, so it lives in its own line.
const TypeChaosExperiment = "Experiment"

// TypeElasticSan is the portable type for an Azure Elastic SAN resource
// (Microsoft.ElasticSan/elasticSans). Azure-only, so it lives in its own line.
const TypeElasticSan = "ElasticSan"

// TypeAmlFilesystem is the portable type for an Azure Managed Lustre resource
// (Microsoft.StorageCache/amlFilesystems). Azure-only, so it lives in its own
// line.
const TypeAmlFilesystem = "AmlFilesystem"

// TypeConfigurationStore is the portable type for an Azure App Configuration
// resource (Microsoft.AppConfiguration/configurationStores). Azure-only, so it
// lives in its own line.
const TypeConfigurationStore = "ConfigurationStore"

// TypeRedisEnterprise is the portable type for an Azure Redis Enterprise cluster
// (Microsoft.Cache/redisEnterprise). Azure-only, so it lives in its own line.
const TypeRedisEnterprise = "RedisEnterprise"

// TypeHealthcareWorkspace is the portable type for an Azure Health Data Services
// workspace (Microsoft.HealthcareApis/workspaces). Azure-only, so it lives in its
// own line.
const TypeHealthcareWorkspace = "Workspace"

// TypeMongoCluster is the portable type for an Azure Cosmos DB for MongoDB (vCore)
// cluster (Microsoft.DocumentDB/mongoClusters). Azure-only, so it lives in its own
// line.
const TypeMongoCluster = "MongoCluster"

// TypeBatchAccount is the portable type for an Azure Batch account
// (Microsoft.Batch/batchAccounts). Azure-only, so it lives in its own line.
const TypeBatchAccount = "BatchAccount"

// TypeStreamingJob is the portable type for an Azure Stream Analytics job
// (Microsoft.StreamAnalytics/streamingjobs). Azure-only, so it lives in its own
// line.
const TypeStreamingJob = "StreamingJob"

// TypeRecoveryVault is the portable type for an Azure Recovery Services vault
// (Microsoft.RecoveryServices/vaults). Azure-only, so it lives in its own line.
const TypeRecoveryVault = "Vault"

// TypeIoTHub is the portable type for an Azure IoT Hub
// (Microsoft.Devices/IotHubs). Azure-only, so it lives in its own line.
const TypeIoTHub = "IotHub"

// TypeAPIManagementService is the portable type for an Azure API Management
// service (Microsoft.ApiManagement/service). Azure-only, so it lives in its own
// line.
const TypeAPIManagementService = "Service"

// TypeLogicWorkflow is the portable type for an Azure Logic Apps (Consumption)
// workflow (Microsoft.Logic/workflows). Azure-only, so it lives in its own line.
const TypeLogicWorkflow = "Workflow"

// sqlVMOptInTagKey and sqlVMOptInTagValue mark a compute VM as opting in to a
// paired Microsoft.SqlVirtualMachine overlay row in discovery. Only Azure VMs
// carrying the tag get the overlay, so plain VMs, and every AWS/GCP VM, are
// unaffected.
const (
	sqlVMOptInTagKey   = "cloudemu:sqlvm"
	sqlVMOptInTagValue = "true"
)

// Azure/GCP managed-SQL server types. These portable types map to per-cloud
// native type strings in Resource Graph (Azure) and Cloud Asset (GCP). AWS RDS
// uses TypeDBInstance/DBCluster/DBSnapshot above.
const (
	TypeSQLServer       = "SqlServer"              // Azure SQL logical server
	TypeMySQLFlex       = "MySqlFlexibleServer"    // Azure Database for MySQL Flexible Server
	TypePostgresFlex    = "PostgresFlexibleServer" // Azure Database for PostgreSQL Flexible Server
	TypeSQLInstance     = "SqlInstance"            // GCP Cloud SQL instance
	TypeManagedInstance = "SqlManagedInstance"     // Azure SQL Managed Instance
	TypeAlloyDBCluster  = "AlloyDBCluster"         // GCP AlloyDB cluster
	TypeSQLDatabase     = "SqlDatabase"            // Azure SQL logical database
)

func (e *Engine) walkCompute(ctx context.Context) ([]Resource, error) {
	// Resource discovery is an internal/system walk: managed (service-owned)
	// instances still exist and must be discoverable even when the account
	// hides them from the public Describe API, so opt in explicitly.
	instances, err := e.drivers.Compute.DescribeInstances(ctx, nil, nil,
		computedriver.DescribeInstancesOptions{IncludeManagedResources: true})
	if err != nil {
		return nil, fmt.Errorf("walkCompute: %w", err)
	}

	out := make([]Resource, 0, len(instances))

	// Map each instance to its id so an attached volume's managedBy
	// back-reference resolves to the same id the VM row carries (RG-aware and,
	// on Azure, under its ARM name), instead of an id not in the inventory.
	armByInstance := make(map[string]string, len(instances))
	for i := range instances {
		inst := &instances[i]
		armByInstance[inst.ID] = e.computeInstanceARN(e.azureName(inst.Tags, azureVMNameTag, inst.ID), inst.ResourceGroup)
	}

	for i := range instances {
		inst := &instances[i]

		props := map[string]any{}
		putStr(props, "priority", inst.Priority)
		putStr(props, "licenseType", inst.LicenseType)
		putFloat(props, "ocpus", inst.OCPUs)
		putFloat(props, "memoryInGBs", inst.MemoryInGBs)
		// osType nests under storageProfile.osDisk to match the real Azure ARG
		// VM shape (a discoverer reads it there). Only Azure VMs set OSType; the
		// AWS/GCP compute mocks leave it empty, so no Azure shape leaks onto them.
		if inst.OSType != "" {
			props["storageProfile"] = map[string]any{"osDisk": map[string]any{"osType": inst.OSType}}
		}

		// Prefer the instance's own location/resource group (recorded by the ARM
		// create path) so ARG reports where the resource actually lives; fall
		// back to the engine default region for portable-API creations that
		// carry neither.
		region := inst.Region
		if region == "" {
			region = e.region
		}

		out = append(out, Resource{
			Provider: e.provider,
			Service:  ServiceCompute,
			Type:     TypeInstance,
			ID:       e.azureName(inst.Tags, azureVMNameTag, inst.ID),
			ARN:      armByInstance[inst.ID],
			Region:   region,
			Tags:     copyTags(inst.Tags),
			SKU:      inst.InstanceType,
			// State carries the instance's run state so the cost path can bill $0
			// for a terminated/stopped instance's compute. For Azure both PowerOff
			// and Deallocate settle the lifecycle State to "stopped"; GCP reports a
			// stopped instance as "terminated"; either way a non-running State
			// zeroes compute, which is what the cost surfaces want.
			State:      inst.State,
			Zones:      cloneStrings(inst.Zones),
			Properties: orNilProps(props),
		})
	}

	vols, err := e.walkVolumes(ctx, armByInstance)
	if err != nil {
		return nil, err
	}

	out = append(out, vols...)

	snaps, err := e.walkSnapshots(ctx)
	if err != nil {
		return nil, err
	}

	out = append(out, snaps...)

	out = append(out, e.walkSQLVirtualMachines(instances)...)

	return out, nil
}

// walkSQLVirtualMachines synthesizes a Microsoft.SqlVirtualMachine overlay row
// for each Azure compute VM opted in via the cloudemu:sqlvm=true tag. The
// overlay is a pure derived view of the paired VM: it shares the VM's name,
// resource group, region and tags, differing only in the provider segment of
// its id, so it needs no stored state and no driver capability. AWS/GCP VMs
// never reach this (provider-gated), so their discovery output is unchanged.
func (e *Engine) walkSQLVirtualMachines(instances []computedriver.Instance) []Resource {
	if e.provider != ProviderAzure {
		return nil
	}

	out := make([]Resource, 0, len(instances))

	for i := range instances {
		inst := &instances[i]
		if inst.Tags[sqlVMOptInTagKey] != sqlVMOptInTagValue {
			continue
		}

		region := inst.Region
		if region == "" {
			region = e.region
		}

		out = append(out, Resource{
			Provider: e.provider,
			Service:  ServiceCompute,
			Type:     TypeSQLVirtualMachine,
			ID:       e.azureName(inst.Tags, azureVMNameTag, inst.ID),
			ARN:      e.computeSQLVirtualMachineARN(e.azureName(inst.Tags, azureVMNameTag, inst.ID), inst.ResourceGroup),
			Region:   region,
			Tags:     copyTags(inst.Tags),
		})
	}

	return out
}

// walkSnapshots surfaces block-storage snapshots (EBS / GCE / Azure disk
// snapshots) so they appear in the inventory/search APIs.
func (e *Engine) walkSnapshots(ctx context.Context) ([]Resource, error) {
	snaps, err := e.drivers.Compute.DescribeSnapshots(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkCompute snapshots: %w", err)
	}

	return e.emitSimple(ServiceCompute, TypeSnapshot, len(snaps),
		func(i int) (string, string, map[string]string) {
			if name, id, ok := e.azureNamedID(snaps[i].Tags, azureSnapshotNameTag, "Microsoft.Compute", "snapshots"); ok {
				return name, id, snaps[i].Tags
			}

			return shortName(snaps[i].ID), e.computeSnapshotARN(snaps[i].ID, e.azureRGFromTags(snaps[i].Tags)), snaps[i].Tags
		}), nil
}

// walkVolumes surfaces block volumes (EBS / Azure managed disks / GCE PDs) as
// first-class resources, so a discoverer sees them the way the real cloud APIs
// do. ManagedBy links the volume to its owning instance.
func (e *Engine) walkVolumes(ctx context.Context, armByInstance map[string]string) ([]Resource, error) {
	vols, err := e.drivers.Compute.DescribeVolumes(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkCompute volumes: %w", err)
	}

	out := make([]Resource, 0, len(vols))

	for i := range vols {
		v := &vols[i]

		props := map[string]any{"diskSizeGB": v.Size}
		putInt(props, "diskIOPSReadWrite", v.IOPS)
		putInt(props, "diskMBpsReadWrite", v.Throughput)
		putStr(props, "diskState", v.State)
		putStr(props, "tier", v.Tier)

		managedBy := ""
		if v.AttachedTo != "" {
			managedBy = firstNonEmpty(armByInstance[v.AttachedTo], e.computeInstanceARN(v.AttachedTo, ""))
		}

		id, arn := shortName(v.ID), e.computeVolumeARN(v.ID, e.azureRGFromTags(v.Tags))
		if name, armID, ok := e.azureNamedID(v.Tags, azureDiskNameTag, "Microsoft.Compute", "disks"); ok {
			id, arn = name, armID
		}

		out = append(out, Resource{
			Provider: e.provider,
			Service:  ServiceCompute,
			Type:     TypeVolume,
			ID:       id,
			ARN:      arn,
			// Azure managed disks record their region on VolumeInfo.Location; it is
			// empty for AWS/GCP, so those fall back to e.region unchanged.
			Region:     firstNonEmpty(v.Location, e.region),
			Tags:       copyTags(v.Tags),
			SKU:        v.VolumeType,
			SKUTier:    v.Tier,
			ManagedBy:  managedBy,
			Zones:      zonesOf(v.AvailabilityZone),
			Properties: props,
		})
	}

	return out, nil
}

// azureNetLocation returns the Azure region recorded in the optional
// AzureNetworkMetadata capability for a virtual network, network security group
// or route table. It falls back to the engine region when the provider is not
// Azure, the capability is absent, or no metadata was stored (a portable-API
// creation), which is also what every non-Azure provider gets, so their rows
// are unchanged. This is where the real per-resource region lives: the
// cross-cloud VPCInfo/SecurityGroupInfo/RouteTable models carry none.
func (e *Engine) azureNetLocation(ctx context.Context, azMeta netdriver.AzureNetworkMetadata, kind, id string) string {
	if azMeta == nil {
		return e.region
	}

	if loc := azureMetaLocation(ctx, azMeta, kind, id); loc != "" {
		return loc
	}

	return e.region
}

// azureMetaLocation returns the stored region for one Azure network resource, or
// "" when the kind carries no metadata region or none was recorded. A not-found
// lookup yields a zero-value metadata whose Location is "", which the caller
// treats the same as "no region".
func azureMetaLocation(ctx context.Context, azMeta netdriver.AzureNetworkMetadata, kind, id string) string {
	switch kind {
	case netKindVPC:
		md, _ := azMeta.GetAzureVNetMetadata(ctx, id)
		return md.Location
	case netKindSecurityGroup:
		md, _ := azMeta.GetAzureNSGMetadata(ctx, id)
		return md.Location
	case netKindRouteTable:
		md, _ := azMeta.GetAzureRouteTableMetadata(ctx, id)
		return md.Location
	default:
		return ""
	}
}

func (e *Engine) walkNetworking(ctx context.Context) ([]Resource, error) {
	out := []Resource{}

	// AzureNetworkMetadata is an optional, type-asserted capability (only the
	// Azure provider implements it) that records the per-resource region the
	// cross-cloud models cannot. AWS/GCP fail the assertion, so azMeta is nil and
	// every row keeps e.region.
	azMeta, _ := e.drivers.Networking.(netdriver.AzureNetworkMetadata)

	vpcs, err := e.drivers.Networking.DescribeVPCs(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking vpcs: %w", err)
	}

	vnets := make(map[string]azureVNetRef, len(vpcs))

	for _, v := range vpcs {
		if e.isAzureSyntheticVNetAnchor(v.Tags) {
			continue
		}

		var props map[string]any
		if v.CIDRBlock != "" {
			props = map[string]any{"addressSpace": map[string]any{"addressPrefixes": []string{v.CIDRBlock}}}
		}

		id, arn := e.netIdentity(netKindVPC, v.ID, v.Tags, azureVNetNameTag)
		region := e.azureNetLocation(ctx, azMeta, netKindVPC, v.ID)
		vnets[v.ID] = azureVNetRef{name: id, rg: azureResourceGroupOrDefault(e.azureRGFromTags(v.Tags)), location: region}

		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeVPC,
			ID: id, ARN: arn, Region: region, Tags: copyTags(v.Tags),
			Properties: props,
		})
	}

	subnets, err := e.drivers.Networking.DescribeSubnets(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking subnets: %w", err)
	}

	for _, s := range subnets {
		var props map[string]any
		if s.CIDRBlock != "" {
			props = map[string]any{"addressPrefix": s.CIDRBlock}
		}

		row := Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeSubnet,
			ID:     s.ID,
			ARN:    e.networkARN(netKindSubnet, s.ID, e.azureRGFromTags(s.Tags)),
			Region: e.region, Tags: copyTags(s.Tags),
			Properties: props,
		}
		e.azureSubnetIdentity(&row, s.VPCID, vnets)

		out = append(out, row)
	}

	sgs, err := e.drivers.Networking.DescribeSecurityGroups(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking sgs: %w", err)
	}

	for _, sg := range sgs {
		id, arn := e.netIdentity(netKindSecurityGroup, sg.ID, sg.Tags, azureNSGNameTag)
		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeSecurityGroup,
			ID: id, ARN: arn,
			Region: e.azureNetLocation(ctx, azMeta, netKindSecurityGroup, sg.ID), Tags: copyTags(sg.Tags),
		})
	}

	firewalls, err := e.walkGCPFirewalls(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking firewalls: %w", err)
	}

	out = append(out, firewalls...)

	eips, err := e.drivers.Networking.DescribeAddresses(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking addresses: %w", err)
	}

	for _, eip := range eips {
		var props map[string]any
		if eip.AllocationMethod != "" {
			props = map[string]any{"publicIPAllocationMethod": eip.AllocationMethod}
		}

		id, arn := e.netIdentity(netKindElasticIP, eip.AllocationID, eip.Tags, azurePublicIPNameTag)
		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeElasticIP,
			ID: id, ARN: arn,
			Region: firstNonEmpty(eip.Location, e.region), Tags: copyTags(eip.Tags),
			SKU:        eip.SKU,
			Properties: props,
		})
	}

	natgws, err := e.drivers.Networking.DescribeNATGateways(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking nat gateways: %w", err)
	}

	for _, ng := range natgws {
		id, arn := e.netIdentity(netKindNATGateway, ng.ID, ng.Tags, azureNATGatewayNameTag)
		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeNATGateway,
			ID: id, ARN: arn,
			Region: firstNonEmpty(ng.Location, e.region), Tags: copyTags(ng.Tags),
		})
	}

	igws, err := e.drivers.Networking.DescribeInternetGateways(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking internet gateways: %w", err)
	}

	for _, igw := range igws {
		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeInternetGateway,
			ID:     igw.ID,
			ARN:    e.networkARN(netKindInternetGW, igw.ID, e.azureRGFromTags(igw.Tags)),
			Region: e.region, Tags: copyTags(igw.Tags),
		})
	}

	peerings, err := e.drivers.Networking.DescribePeeringConnections(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking peering connections: %w", err)
	}

	for _, pc := range peerings {
		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypePeeringConnection,
			ID:     pc.ID,
			ARN:    e.networkARN(netKindPeering, pc.ID, e.azureRGFromTags(pc.Tags)),
			Region: e.region, Tags: copyTags(pc.Tags),
		})
	}

	rts, err := e.drivers.Networking.DescribeRouteTables(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking route tables: %w", err)
	}

	for _, rt := range rts {
		id, arn := e.netIdentity(netKindRouteTable, rt.ID, rt.Tags, azureRouteTableNameTag)
		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeRouteTable,
			ID: id, ARN: arn,
			Region: e.azureNetLocation(ctx, azMeta, netKindRouteTable, rt.ID), Tags: copyTags(rt.Tags),
		})
	}

	ifaces, err := e.walkNetworkInterfaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkNetworking interfaces: %w", err)
	}

	out = append(out, ifaces...)

	out = append(out, e.walkApplicationSecurityGroups(ctx)...)

	return append(out, e.walkPublicIPPrefixes(ctx)...), nil
}

// walkGCPFirewalls lists the GCP firewall rules, which take the place of
// security groups there. The other clouds have none.
func (e *Engine) walkGCPFirewalls(ctx context.Context) ([]Resource, error) {
	svc, ok := netdriver.NetworkingAs[netdriver.GCPFirewalls](e.drivers.Networking)
	if !ok {
		return nil, nil
	}

	rules, err := svc.ListGCPFirewalls(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]Resource, 0, len(rules))

	for i := range rules {
		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeSecurityGroup,
			ID: rules[i].ID, ARN: e.networkARN(netKindSecurityGroup, rules[i].ID, ""), Region: e.region,
		})
	}

	return out, nil
}

// walkPublicIPPrefixes adds Azure public IP prefixes when the driver models them
// (an optional, type-asserted capability only the Azure provider implements).
// AWS/GCP fail the assertion and contribute nothing.
//
//nolint:dupl // mirrors walkApplicationSecurityGroups over a distinct type-asserted Azure capability
func (e *Engine) walkPublicIPPrefixes(ctx context.Context) []Resource {
	svc, ok := e.drivers.Networking.(netdriver.AzurePublicIPPrefixes)
	if !ok {
		return nil
	}

	prefixes := svc.ListAzurePublicIPPrefixes(ctx, "")

	out := make([]Resource, 0, len(prefixes))

	for i := range prefixes {
		region := prefixes[i].Location
		if region == "" {
			region = e.region
		}

		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypePublicIPPrefix,
			ID:     prefixes[i].Name,
			ARN:    e.networkARN(netKindPubIPPrefix, prefixes[i].Name, prefixes[i].ResourceGroup),
			Region: region, Tags: copyTags(prefixes[i].Tags),
		})
	}

	return out
}

// walkApplicationSecurityGroups adds Azure application security groups when the
// driver models them (an optional, type-asserted capability only the Azure
// provider implements). AWS/GCP fail the assertion and contribute nothing.
//
//nolint:dupl // mirrors walkPublicIPPrefixes over a distinct type-asserted Azure capability
func (e *Engine) walkApplicationSecurityGroups(ctx context.Context) []Resource {
	svc, ok := e.drivers.Networking.(netdriver.AzureApplicationSecurityGroups)
	if !ok {
		return nil
	}

	asgs := svc.ListAzureApplicationSecurityGroups(ctx, "")

	out := make([]Resource, 0, len(asgs))

	for i := range asgs {
		region := asgs[i].Location
		if region == "" {
			region = e.region
		}

		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeAppSecurityGroup,
			ID:     asgs[i].Name,
			ARN:    e.networkARN(netKindAppSecGroup, asgs[i].Name, asgs[i].ResourceGroup),
			Region: region, Tags: copyTags(asgs[i].Tags),
		})
	}

	return out
}

// walkNetworkInterfaces adds interfaces when the driver models them.
//
// They are an optional capability, so a driver without them contributes
// nothing rather than failing the whole walk: a cloud that has no interfaces
// has none to discover, which is not an error.
func (e *Engine) walkNetworkInterfaces(ctx context.Context) ([]Resource, error) {
	if azNICs, ok := e.drivers.Networking.(netdriver.AzureNetworkInterfaces); ok && e.provider == ProviderAzure {
		return e.walkAzureNetworkInterfaces(ctx, azNICs)
	}

	enisDriver, ok := e.drivers.Networking.(netdriver.NetworkInterfaces)
	if !ok {
		return nil, nil
	}

	// A driver that models interfaces and then fails to list them has a real
	// problem, and swallowing it would report a complete inventory that is
	// missing whatever the walk could not read.
	enis, err := enisDriver.DescribeNetworkInterfaces(ctx, nil)
	if err != nil {
		return nil, err
	}

	out := make([]Resource, 0, len(enis))

	for _, eni := range enis {
		out = append(out, Resource{
			Provider: e.provider, Service: ServiceNetworking, Type: TypeNetworkIface,
			ID:     eni.ID,
			ARN:    e.networkARN(netKindNetworkIface, eni.ID, e.azureRGFromTags(eni.Tags)),
			Region: e.region, Tags: copyTags(eni.Tags),
		})
	}

	return out, nil
}

func (e *Engine) walkStorage(ctx context.Context) ([]Resource, error) {
	buckets, err := e.drivers.Storage.ListBuckets(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkStorage: %w", err)
	}

	out, accounts, err := e.walkStorageAccounts(ctx)
	if err != nil {
		return nil, err
	}

	for _, b := range buckets {
		// A legacy default-namespace container that shares an account's name
		// is reported once, as the account.
		if accounts[b.Name] {
			continue
		}

		tags, tagErr := e.drivers.Storage.GetBucketTagging(ctx, b.Name)
		if tagErr != nil {
			// NotFound means the bucket was deleted between ListBuckets and
			// this tagging lookup. Skip it from the inventory; any other
			// error is real and must propagate.
			if cerrors.IsNotFound(tagErr) {
				continue
			}

			return nil, fmt.Errorf("walkStorage tags %q: %w", b.Name, tagErr)
		}

		region := b.Region
		if region == "" {
			region = e.region
		}

		res := Resource{
			Provider: e.provider, Service: ServiceStorage, Type: TypeBucket,
			ID:     b.Name,
			ARN:    e.storageBucketARN(b.Name, ""),
			Region: region, Tags: tags,
		}

		if err := e.applyStorageAttrs(ctx, &res, b.Name, e.storageBucketARN); err != nil {
			return nil, err
		}

		if err := e.applyStoredBytes(ctx, &res); err != nil {
			return nil, err
		}

		out = append(out, res)
	}

	return out, nil
}

// walkStorageAccounts emits one row per storage account for a driver that
// models accounts as their own resource (Azure), and returns the set of
// account names. Other drivers contribute nothing.
func (e *Engine) walkStorageAccounts(ctx context.Context) ([]Resource, map[string]bool, error) {
	lister, ok := e.drivers.Storage.(storagedriver.AzureStorageAccounts)
	if !ok {
		return nil, nil, nil
	}

	accounts, err := lister.ListStorageAccounts(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("walkStorage accounts: %w", err)
	}

	out := make([]Resource, 0, len(accounts))
	names := make(map[string]bool, len(accounts))

	for i := range accounts {
		a := &accounts[i]
		names[a.Name] = true

		res := Resource{
			Provider: e.provider, Service: ServiceStorage, Type: TypeBucket,
			ID:     a.Name,
			ARN:    e.storageAccountARN(a.Name, a.ResourceGroup),
			Region: e.region, Tags: map[string]string{},
		}

		if attrer, ok := e.drivers.Storage.(storagedriver.BucketAttributes); ok {
			if attrs, aErr := attrer.BucketAttributes(ctx, a.Name); aErr == nil && len(attrs.Tags) > 0 {
				res.Tags = copyTags(attrs.Tags)
			}
		}

		if err := e.applyStorageAttrs(ctx, &res, a.Name, e.storageAccountARN); err != nil {
			return nil, nil, err
		}

		if err := e.applyStoredBytes(ctx, &res); err != nil {
			return nil, nil, err
		}

		out = append(out, res)
	}

	return out, names, nil
}

// applyStoredBytes records what the bucket res stores, for a driver that can
// tell. A bucket deleted since it was listed stores nothing.
func (e *Engine) applyStoredBytes(ctx context.Context, res *Resource) error {
	usage, ok := e.drivers.Storage.(storagedriver.BucketUsage)
	if !ok {
		return nil
	}

	stored, err := usage.StoredBytes(ctx, res.ID)
	if err != nil && !cerrors.IsNotFound(err) {
		return fmt.Errorf("walkStorage usage %q: %w", res.ID, err)
	}

	res.StoredBytes = stored

	return nil
}

// applyStorageAttrs folds a bucket's optional storage-account attributes onto
// res: SKU/kind/access-tier for cost discovery, plus (for Azure) the account's
// real resource group and region, since the cross-cloud bucket carries neither.
// These keep ARG / exportTemplate from reporting "default"/us-east-1. A non-nil
// error is load-bearing (a silent drop would lose the cost fields), so it
// propagates. Providers without the capability leave res unchanged.
func (e *Engine) applyStorageAttrs(ctx context.Context, res *Resource, name string, arnOf func(name, rg string) string) error {
	attrer, ok := e.drivers.Storage.(storagedriver.BucketAttributes)
	if !ok {
		return nil
	}

	a, err := attrer.BucketAttributes(ctx, name)
	if err != nil {
		return fmt.Errorf("walkStorage attributes %q: %w", name, err)
	}

	res.SKU = a.SKU
	res.Kind = a.Kind

	if a.ResourceGroup != "" {
		res.ARN = arnOf(name, a.ResourceGroup)
	}

	if a.Location != "" {
		res.Region = a.Location
	}

	if a.AccessTier != "" {
		res.Properties = map[string]any{"accessTier": a.AccessTier}
	}

	return nil
}

func (e *Engine) walkDatabase(ctx context.Context) ([]Resource, error) {
	tables, err := e.drivers.Database.ListTables(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkDatabase: %w", err)
	}

	out := make([]Resource, 0, len(tables))

	for _, name := range tables {
		tags, tagErr := e.drivers.Database.ListTagsOfResource(ctx, name)
		if tagErr != nil {
			// Race window: table was deleted between ListTables and the
			// tagging lookup. Skip the now-gone resource. Any other error
			// is real and must propagate.
			if cerrors.IsNotFound(tagErr) {
				continue
			}

			return nil, fmt.Errorf("walkDatabase tags %q: %w", name, tagErr)
		}

		res := Resource{
			Provider: e.provider, Service: ServiceDatabase, Type: TypeTable,
			ID:     name,
			ARN:    e.databaseTableARN(name, ""),
			Region: e.region, Tags: tags,
		}

		if err := e.applyDatabaseAttrs(ctx, &res, name); err != nil {
			return nil, err
		}

		out = append(out, res)
	}

	return out, nil
}

// applyDatabaseAttrs folds a table's optional account attributes onto res: kind,
// offer type, capabilities and free-tier for cost discovery, plus (for Azure
// Cosmos DB) the account's real resource group and region, since the cross-cloud
// table carries neither. These keep ARG / exportTemplate from reporting
// "default"/us-east-1. A non-nil error is load-bearing (a silent drop would lose
// the cost attributes), so it propagates. Providers without the capability leave
// res unchanged.
func (e *Engine) applyDatabaseAttrs(ctx context.Context, res *Resource, name string) error {
	attrer, ok := e.drivers.Database.(dbdriver.TableAttributes)
	if !ok {
		return nil
	}

	a, err := attrer.TableAttributes(ctx, name)
	if err != nil {
		return fmt.Errorf("walkDatabase attributes %q: %w", name, err)
	}

	res.Kind = a.Kind

	if a.ResourceGroup != "" {
		res.ARN = e.databaseTableARN(name, a.ResourceGroup)
	}

	if a.Location != "" {
		res.Region = a.Location
	}

	props := map[string]any{}
	putStr(props, "databaseAccountOfferType", a.OfferType)

	if len(a.Capabilities) > 0 {
		caps := make([]any, 0, len(a.Capabilities))
		for _, c := range a.Capabilities {
			caps = append(caps, map[string]any{"name": c})
		}

		props["capabilities"] = caps
	}

	if a.EnableFreeTier {
		props["enableFreeTier"] = true
	}

	res.Properties = orNilProps(props)

	return nil
}

func (e *Engine) walkServerless(ctx context.Context) ([]Resource, error) {
	fns, err := e.drivers.Serverless.ListFunctions(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkServerless: %w", err)
	}

	out := make([]Resource, 0, len(fns))

	for i := range fns {
		// FunctionInfo carries a populated ARN; use it directly rather than
		// re-deriving, so the value matches what the function's own service
		// returned.
		arn := fns[i].ARN
		if arn == "" {
			arn = e.serverlessFunctionARN(fns[i].Name)
		}

		out = append(out, Resource{
			Provider: e.provider, Service: ServiceServerless, Type: TypeFunction,
			ID:     fns[i].Name,
			ARN:    arn,
			Region: e.region, Tags: copyTags(fns[i].Tags),
		})
	}

	return out, nil
}

// walkDatabricks lists Databricks workspaces from the control-plane driver.
// Workspaces are ARM resources whose driver is wired in separately from the
// five portable service drivers, so they need their own walker to appear in
// the cross-service inventory (and therefore in Resource Graph results).
func (e *Engine) walkDatabricks(ctx context.Context) ([]Resource, error) {
	workspaces, err := e.drivers.Databricks.ListWorkspaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkDatabricks: %w", err)
	}

	out := make([]Resource, 0, len(workspaces))

	for i := range workspaces {
		region := workspaces[i].Location
		if region == "" {
			region = e.region
		}

		w := &workspaces[i]

		props := map[string]any{}
		putStr(props, "workspaceId", w.WorkspaceID)
		putStr(props, "provisioningState", w.ProvisioningState)

		out = append(out, Resource{
			Provider: e.provider, Service: ServiceDatabricks, Type: TypeWorkspace,
			ID:     w.Name,
			ARN:    w.ID,
			Region: region, Tags: copyTags(w.Tags),
			SKU:        w.SKUName,
			SKUTier:    w.SKUTier,
			Properties: orNilProps(props),
		})
	}

	return out, nil
}

// walkKubernetes surfaces managed Kubernetes clusters (EKS/GKE/AKS) and their
// node groups. The provider supplies a DiscoverClusters adapter; each cluster
// becomes a Cluster resource and each node group / node pool / agent pool a
// NodeGroup resource, so a client enumerating inventory sees them the way real
// RE2 / Resource Graph / Cloud Asset would.
func (e *Engine) walkKubernetes(ctx context.Context) ([]Resource, error) {
	clusters, err := e.drivers.Kubernetes.DiscoverClusters(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkKubernetes: %w", err)
	}

	out := []Resource{}

	for i := range clusters {
		c := clusters[i]

		region := c.Region
		if region == "" {
			region = e.region
		}

		clusterARN := c.ARN
		if clusterARN == "" {
			clusterARN = e.kubernetesClusterARN(region, c.ResourceGroup, c.Name)
		}

		cluster := Resource{
			Provider: e.provider, Service: ServiceKubernetes, Type: TypeCluster,
			ID:     c.Name,
			ARN:    clusterARN,
			Region: region, Tags: copyTags(c.Tags),
		}
		applyAttrs(&cluster, &c.Attrs)
		out = append(out, cluster)

		for j := range c.NodeGroups {
			ng := &c.NodeGroups[j]

			pool := Resource{
				Provider: e.provider, Service: ServiceKubernetes, Type: TypeNodeGroup,
				ID:     ng.Name,
				ARN:    e.kubernetesNodeGroupARN(region, c.ResourceGroup, c.Name, ng.Name),
				Region: region,
			}
			applyAttrs(&pool, &ng.Attrs)
			out = append(out, pool)
		}
	}

	return out, nil
}

// walkRelationalDB surfaces managed relational database servers (RDS/Aurora,
// Azure SQL, Azure MySQL/PostgreSQL Flexible Server, Cloud SQL). The provider
// supplies a DiscoverDatabases adapter; each server becomes a relational-db
// resource whose Type carries the per-cloud kind so Resource Explorer /
// Resource Graph / Cloud Asset can translate it to the native type string.
func (e *Engine) walkRelationalDB(ctx context.Context) ([]Resource, error) {
	dbs, err := e.drivers.RelationalDB.DiscoverDatabases(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkRelationalDB: %w", err)
	}

	out := []Resource{}

	for i := range dbs {
		d := dbs[i]

		region := d.Region
		if region == "" {
			region = e.region
		}

		typ := d.Type
		if typ == "" {
			typ = TypeDBInstance
		}

		svc := d.Service
		if svc == "" {
			svc = ServiceRelationalDB
		}

		r := Resource{
			Provider: e.provider, Service: svc, Type: typ,
			ID:     d.Name,
			ARN:    d.ARN,
			Region: region, Tags: copyTags(d.Tags),
		}
		applyAttrs(&r, &d.Attrs)
		out = append(out, r)
	}

	return out, nil
}

// walkVMSS surfaces VM scale sets (Azure VMSS) from the ScaleSets discovery
// adapter, each with its SKU (name/tier/capacity) and nested
// virtualMachineProfile properties.
func (e *Engine) walkVMSS(ctx context.Context) ([]Resource, error) {
	sets, err := e.drivers.ScaleSets.DiscoverScaleSets(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkVMSS: %w", err)
	}

	out := make([]Resource, 0, len(sets))

	for i := range sets {
		s := sets[i]

		region := s.Region
		if region == "" {
			region = e.region
		}

		r := Resource{
			Provider: e.provider, Service: ServiceCompute, Type: TypeScaleSet,
			ID:     s.Name,
			ARN:    s.ARN,
			Region: region, Tags: copyTags(s.Tags),
		}
		applyAttrs(&r, &s.Attrs)
		out = append(out, r)
	}

	return out, nil
}

// walkAppServicePlans surfaces App Service plans (Azure serverfarms) from the
// AppServicePlans discovery adapter, each carrying its pricing tier as sku.
func (e *Engine) walkAppServicePlans(ctx context.Context) ([]Resource, error) {
	plans, err := e.drivers.AppServicePlans.DiscoverAppServicePlans(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkAppServicePlans: %w", err)
	}

	out := make([]Resource, 0, len(plans))

	for i := range plans {
		p := plans[i]

		region := p.Region
		if region == "" {
			region = e.region
		}

		r := Resource{
			Provider: e.provider, Service: ServiceAppService, Type: TypeAppServicePlan,
			ID:     p.Name,
			ARN:    p.ARN,
			Region: region, Tags: copyTags(p.Tags),
		}
		applyAttrs(&r, &p.Attrs)
		out = append(out, r)
	}

	return out, nil
}

// firstNonEmpty returns a if it is non-empty, otherwise b. Used by the walkers
// to pick a resource's tag-operation ARN with a fallback for providers that
// model no ARN.
func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}

	return b
}

func copyTags(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}

	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}

	return out
}

// applyAttrs copies the generic attribute slots from a Discovered* projection
// onto the emitted Resource. Kept in one place so every walker fills the slots
// identically, with no per-type branching.
func applyAttrs(r *Resource, a *Attributes) {
	r.SKU = a.SKU
	r.SKUTier = a.SKUTier
	r.SKUCapacity = a.SKUCapacity
	r.Kind = a.Kind
	r.ManagedBy = a.ManagedBy
	r.Zones = cloneStrings(a.Zones)
	r.Properties = cloneProps(a.Properties)
}

func cloneStrings(s []string) []string {
	if len(s) == 0 {
		return nil
	}

	return append([]string(nil), s...)
}

func cloneProps(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}

	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}

	return out
}

// orNilProps returns nil for an empty map so an empty Properties bag is omitted
// downstream rather than rendered as an empty object.
func orNilProps(m map[string]any) map[string]any {
	if len(m) == 0 {
		return nil
	}

	return m
}

func putStr(m map[string]any, key, val string) {
	if val != "" {
		m[key] = val
	}
}

func putInt(m map[string]any, key string, val int) {
	if val > 0 {
		m[key] = val
	}
}

func putFloat(m map[string]any, key string, val float64) {
	if val > 0 {
		m[key] = val
	}
}

func zonesOf(zone string) []string {
	if zone == "" {
		return nil
	}

	return []string{zone}
}

// shortName returns the last path segment of an id (the resource's short name),
// or the id unchanged when it has no separator.
func shortName(id string) string {
	for i := len(id) - 1; i >= 0; i-- {
		if id[i] == '/' {
			return id[i+1:]
		}
	}

	return id
}

// emitSimple builds one Resource per item for the flat, region-agnostic
// resource kinds (secrets, repositories, queues, topics, …) whose walkers
// differ only by which driver they list and how they project an item onto an
// (id, arn, tags) triple. Empty arn falls back to id. Keeping the boilerplate
// here lets each walker be a one-line list + projection.
func (e *Engine) emitSimple(
	service, typ string, n int, at func(i int) (id, arn string, tags map[string]string),
) []Resource {
	return e.emitSimpleRegion(service, typ, n,
		func(i int) (string, string, string, map[string]string) {
			id, arn, tags := at(i)
			return id, arn, "", tags
		})
}

// emitSimpleRegion is emitSimple for walkers whose item carries its own
// location. An empty region falls back to the engine's region.
func (e *Engine) emitSimpleRegion(
	service, typ string, n int, at func(i int) (id, arn, region string, tags map[string]string),
) []Resource {
	out := make([]Resource, 0, n)

	for i := range n {
		id, arn, region, tags := at(i)
		if arn == "" {
			arn = id
		}

		if region == "" {
			region = e.region
		}

		out = append(out, Resource{
			Provider: e.provider, Service: service, Type: typ,
			ID:     id,
			ARN:    arn,
			Region: region,
			Tags:   tags,
		})
	}

	return out
}

// azureDNSZoneRegion is the location Azure DNS zones always report: the ARM
// Microsoft.Network/dnsZones resource is global, whatever location it is PUT with.
const azureDNSZoneRegion = "global"

// azureLBLocations maps each Azure load balancer name to its ARM location.
// Empty off Azure or when the driver does not model ARM load balancers.
func (e *Engine) azureLBLocations(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}

	if e.provider != ProviderAzure {
		return out, nil
	}

	lbs, ok := e.drivers.LoadBalancer.(lbdriver.AzureLoadBalancers)
	if !ok {
		return out, nil
	}

	list, err := lbs.ListAzureLoadBalancers(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("walkLoadBalancer locations: %w", err)
	}

	for i := range list {
		out[list[i].Name] = list[i].Location
	}

	return out, nil
}

// azureWorkspaceLocations maps each Log Analytics workspace name to its ARM
// location. Empty off Azure or when the driver does not model workspaces.
func (e *Engine) azureWorkspaceLocations(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}

	if e.provider != ProviderAzure {
		return out, nil
	}

	ws, ok := e.drivers.Logging.(loggingdriver.AzureLogging)
	if !ok {
		return out, nil
	}

	list, err := ws.ListWorkspaces(ctx, scope.Scope{})
	if err != nil {
		return nil, fmt.Errorf("walkLogging workspaces: %w", err)
	}

	for i := range list {
		out[list[i].Name] = list[i].Meta.Location
	}

	return out, nil
}

// walkSecrets surfaces managed secrets (Secrets Manager / Secret Manager / Key
// Vault) so they appear in the inventory/search APIs.
func (e *Engine) walkSecrets(ctx context.Context) ([]Resource, error) {
	secrets, err := e.drivers.Secrets.ListSecrets(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkSecrets: %w", err)
	}

	return e.emitSimple(ServiceSecrets, TypeSecret, len(secrets),
		func(i int) (string, string, map[string]string) {
			return secrets[i].Name, secrets[i].ResourceID, secrets[i].Tags
		}), nil
}

// walkKeyVaults surfaces Azure Key Vault vaults (Microsoft.KeyVault/vaults) so
// a vault created via the ARM control plane appears in Resource Graph and the
// inventory/search APIs, keyed by its ARM resource id.
func (e *Engine) walkKeyVaults(ctx context.Context) ([]Resource, error) {
	vaults, err := e.drivers.KeyVaults.ListVaults(ctx, scope.Scope{})
	if err != nil {
		return nil, fmt.Errorf("walkKeyVaults: %w", err)
	}

	return e.emitSimpleRegion(ServiceSecrets, TypeVault, len(vaults),
		func(i int) (string, string, string, map[string]string) {
			return vaults[i].Name, keyVaultARMID(&vaults[i]), vaults[i].Location, vaults[i].Tags
		}), nil
}

// keyVaultARMID builds the Microsoft.KeyVault/vaults ARM id for a discovered
// vault. The subscription is rewritten by the Resource Graph handler to the
// queried subscription; the resource group must be present so the handler can
// project it.
func keyVaultARMID(v *secretsdriver.KVVaultInfo) string {
	sub := v.Scope.Subscription
	if sub == "" {
		sub = azureDefaultResourceGroup
	}

	rg := v.Scope.ResourceGroup
	if rg == "" {
		rg = azureDefaultResourceGroup
	}

	return "/subscriptions/" + sub + "/resourceGroups/" + rg +
		"/providers/Microsoft.KeyVault/vaults/" + v.Name
}

// walkContainerRegistry surfaces container repositories (ECR / Artifact Registry
// / ACR) so they appear in the inventory/search APIs.
func (e *Engine) walkContainerRegistry(ctx context.Context) ([]Resource, error) {
	if regs, ok := e.drivers.ContainerReg.(crdriver.AzureRegistryManager); ok && e.provider == ProviderAzure {
		return e.walkAzureRegistries(ctx, regs)
	}

	repos, err := e.drivers.ContainerReg.ListRepositories(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkContainerRegistry: %w", err)
	}

	return e.emitSimple(ServiceContainer, TypeRepository, len(repos),
		func(i int) (string, string, map[string]string) {
			// Prefer the provider-native ARN (AWS ECR) as the tag-operation handle;
			// fall back to the registry URI for providers that model no ARN (GCP
			// Artifact Registry, ACR).
			return repos[i].Name, firstNonEmpty(repos[i].Arn, repos[i].URI), repos[i].Tags
		}), nil
}

// walkMessageQueue surfaces message queues (SQS / Service Bus / Pub-Sub) so they
// appear in the inventory/search APIs.
func (e *Engine) walkMessageQueue(ctx context.Context) ([]Resource, error) {
	queues, err := e.drivers.MessageQueue.ListQueues(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("walkMessageQueue: %w", err)
	}

	return e.emitSimple(ServiceQueue, TypeQueue, len(queues),
		func(i int) (string, string, map[string]string) {
			arn := queues[i].ARN
			if arn == "" {
				arn = queues[i].URL
			}

			return queues[i].Name, arn, queues[i].Tags
		}), nil
}

// walkNotification surfaces notification topics (SNS / FCM / Notification Hubs)
// so they appear in the inventory/search APIs.
func (e *Engine) walkNotification(ctx context.Context) ([]Resource, error) {
	topics, err := e.drivers.Notification.ListTopics(ctx, scope.Scope{})
	if err != nil {
		return nil, fmt.Errorf("walkNotification: %w", err)
	}

	return e.emitSimple(ServiceNotif, TypeTopic, len(topics),
		func(i int) (string, string, map[string]string) {
			arn := topics[i].ResourceID
			if arn == "" {
				arn = topics[i].ID
			}

			return topics[i].Name, arn, topics[i].Tags
		}), nil
}

// walkDNS surfaces DNS hosted zones (Route 53 / Azure DNS / Cloud DNS) so they
// appear in the inventory/search APIs.
func (e *Engine) walkDNS(ctx context.Context) ([]Resource, error) {
	zones, err := e.drivers.DNS.ListZones(ctx, scope.Scope{})
	if err != nil {
		return nil, fmt.Errorf("walkDNS: %w", err)
	}

	region := ""
	if e.provider == ProviderAzure {
		region = azureDNSZoneRegion
	}

	return e.emitSimpleRegion(ServiceDNS, TypeZone, len(zones),
		func(i int) (string, string, string, map[string]string) {
			return zones[i].Name, zones[i].ID, region, zones[i].Tags
		}), nil
}

// walkLogging surfaces log groups (CloudWatch Logs / Cloud Logging / Log
// Analytics) so they appear in the inventory/search APIs.
func (e *Engine) walkLogging(ctx context.Context) ([]Resource, error) {
	groups, err := e.drivers.Logging.ListLogGroups(ctx, scope.Scope{})
	if err != nil {
		return nil, fmt.Errorf("walkLogging: %w", err)
	}

	locs, err := e.azureWorkspaceLocations(ctx)
	if err != nil {
		return nil, err
	}

	return e.emitSimpleRegion(ServiceLogging, TypeLogGroup, len(groups),
		func(i int) (string, string, string, map[string]string) {
			return groups[i].Name, groups[i].ResourceID, locs[groups[i].Name], groups[i].Tags
		}), nil
}

// walkCache surfaces in-memory cache clusters (ElastiCache / Memorystore /
// Azure Cache for Redis) so they appear in the inventory/search APIs.
func (e *Engine) walkCache(ctx context.Context) ([]Resource, error) {
	caches, err := e.drivers.Cache.ListCaches(ctx, scope.Scope{})
	if err != nil {
		return nil, fmt.Errorf("walkCache: %w", err)
	}

	return e.emitSimpleRegion(ServiceCache, TypeCacheCluster, len(caches),
		func(i int) (string, string, string, map[string]string) {
			// The ARN is the tag-operation handle (AWS ElastiCache). Fall back to
			// the endpoint for providers that model no ARN. Location is empty
			// off Azure, so the engine region applies there.
			return caches[i].Name, firstNonEmpty(caches[i].ARN, caches[i].Endpoint),
				caches[i].Location, caches[i].Tags
		}), nil
}

// walkLoadBalancer surfaces load balancers (ELB/ALB/NLB / Azure Load Balancer /
// GCP forwarding rules) so they appear in the inventory/search APIs.
func (e *Engine) walkLoadBalancer(ctx context.Context) ([]Resource, error) {
	lbs, err := e.drivers.LoadBalancer.DescribeLoadBalancers(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkLoadBalancer: %w", err)
	}

	locs, err := e.azureLBLocations(ctx)
	if err != nil {
		return nil, err
	}

	return e.emitSimpleRegion(ServiceLB, TypeLoadBalancer, len(lbs),
		func(i int) (string, string, string, map[string]string) {
			return lbs[i].Name, lbs[i].ARN, locs[lbs[i].Name], lbs[i].Tags
		}), nil
}

// walkMonitoring surfaces metric alarms (CloudWatch alarms / Azure metric
// alerts / GCP alert policies) so they appear in the inventory/search APIs.
func (e *Engine) walkMonitoring(ctx context.Context) ([]Resource, error) {
	alarms, err := e.drivers.Monitoring.DescribeAlarms(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("walkMonitoring: %w", err)
	}

	return e.emitSimple(ServiceMonitoring, TypeAlarm, len(alarms),
		func(i int) (string, string, map[string]string) {
			// Tags come from the alarm's own tag store (AWS CloudWatch
			// AddAlarmTags / the Resource Groups Tagging API), so a tagged alarm
			// is filterable in GetResources. Non-AWS monitoring mocks leave it
			// empty, matching the prior behavior.
			return alarms[i].Name, e.monitoringAlarmARN(alarms[i].Name), alarms[i].Tags
		}), nil
}

// walkIAM surfaces identity resources (users, roles, policies, and groups;
// IAM / Azure managed identities & role definitions / GCP service accounts &
// roles) so they appear in the inventory/search APIs.
func (e *Engine) walkIAM(ctx context.Context) ([]Resource, error) {
	users, err := e.drivers.IAM.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkIAM users: %w", err)
	}

	roles, err := e.drivers.IAM.ListRoles(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkIAM roles: %w", err)
	}

	policies, err := e.drivers.IAM.ListPolicies(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkIAM policies: %w", err)
	}

	groups, err := e.drivers.IAM.ListGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkIAM groups: %w", err)
	}

	out := e.emitSimple(ServiceIAM, TypeUser, len(users),
		func(i int) (string, string, map[string]string) {
			return users[i].Name, users[i].ARN, users[i].Tags
		})
	out = append(out, e.emitSimple(ServiceIAM, TypeRole, len(roles),
		func(i int) (string, string, map[string]string) {
			return roles[i].Name, roles[i].ARN, roles[i].Tags
		})...)
	out = append(out, e.emitSimple(ServiceIAM, TypePolicy, len(policies),
		func(i int) (string, string, map[string]string) {
			return policies[i].Name, policies[i].ARN, nil
		})...)
	out = append(out, e.emitSimple(ServiceIAM, TypeGroup, len(groups),
		func(i int) (string, string, map[string]string) {
			return groups[i].Name, groups[i].ARN, nil
		})...)

	return out, nil
}

// walkGeneric surfaces resources from a provider-projected GenericResources
// capability (e.g. ML/GenAI services that have no shared driver interface).
func (e *Engine) walkGeneric(ctx context.Context, gr GenericResources) ([]Resource, error) {
	items, err := gr.DiscoverResources(ctx)
	if err != nil {
		return nil, fmt.Errorf("walkGeneric: %w", err)
	}

	out := make([]Resource, 0, len(items))

	for i := range items {
		d := items[i]

		region := d.Region
		if region == "" {
			region = e.region
		}

		r := Resource{
			Provider: e.provider, Service: d.Service, Type: d.Type,
			ID:     d.ID,
			ARN:    d.ARN,
			Region: region, Tags: copyTags(d.Tags),
		}
		applyAttrs(&r, &d.Attrs)
		out = append(out, r)
	}

	return out, nil
}
