// Package builtinroles is the catalog of Azure built-in role definitions.
package builtinroles

import (
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	// createdOn is a fixed timestamp for built-in roles. Real Azure
	// reports the (very old) date the role shipped; the exact value does not
	// matter to consumers, but it must be stable so GETs are deterministic.
	createdOn = "2017-12-05T00:00:00.0000000Z"

	// assignableScope is the root scope built-in roles are assignable
	// at: real built-ins carry assignableScopes ["/"], meaning they can be
	// assigned at any scope in the hierarchy.
	assignableScope = "/"

	// roleType is the type of every built-in role.
	roleType = "BuiltInRole"

	// Action prefixes shared by several built-in roles.
	actBlobContainers = "Microsoft.Storage/storageAccounts/blobServices/containers/"
	actBlobDelegation = "Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action"
	actQueues         = "Microsoft.Storage/storageAccounts/queueServices/queues/"
	actKVKeys         = "Microsoft.KeyVault/vaults/keys/"
	actSupport        = "Microsoft.Support/*"
	actAuthRead       = "Microsoft.Authorization/*/read"
	actAlertRules     = "Microsoft.Insights/alertRules/*"
	actDeployments    = "Microsoft.Resources/deployments/*"
	actRGRead         = "Microsoft.Resources/subscriptions/resourceGroups/read"
	actHealthRead     = "Microsoft.ResourceHealth/availabilityStatuses/read"
	actSBAll          = "Microsoft.ServiceBus/*"
	actEHAll          = "Microsoft.EventHub/*"
	actSBReads        = "Microsoft.ServiceBus/*/queues/read|Microsoft.ServiceBus/*/topics/read|" +
		"Microsoft.ServiceBus/*/topics/subscriptions/read"
)

// builtInRole is one entry of the built-in role catalog. Action lists are
// written as "|"-joined strings to keep the table readable.
type builtInRole struct {
	id, name, description            string
	actions, notActions, dataActions string
}

// kvManagementActions are the control-plane actions the Key Vault data roles
// (Administrator, Secrets Officer) carry in real Azure.
const kvManagementActions = actAuthRead + "|" + actAlertRules + "|" + actDeployments + "|" + actRGRead + "|" +
	actSupport + "|Microsoft.KeyVault/checkNameAvailability/read|Microsoft.KeyVault/deletedVaults/read|" +
	"Microsoft.KeyVault/locations/*/read|Microsoft.KeyVault/vaults/*/read|Microsoft.KeyVault/operations/read"

// List returns every built-in role definition, ordered by id. Each call
// builds new values, so a caller may keep or change them.
func List() []driver.AzureRoleDefinition {
	catalog := slices.Concat(coreRoles(), resourceRoles(), platformRoles())
	out := make([]driver.AzureRoleDefinition, len(catalog))

	for i := range catalog {
		out[i] = catalog[i].definition()
	}

	slices.SortFunc(out, func(a, b driver.AzureRoleDefinition) int { return strings.Compare(a.ID, b.ID) })

	return out
}

func (r *builtInRole) definition() driver.AzureRoleDefinition {
	return driver.AzureRoleDefinition{
		ID:          r.id,
		RoleName:    r.name,
		Description: r.description,
		Type:        roleType,
		Permissions: []driver.AzureRolePermission{{
			Actions:     splitActions(r.actions),
			NotActions:  splitActions(r.notActions),
			DataActions: splitActions(r.dataActions),
		}},
		AssignableScopes: []string{assignableScope},
		CreatedOn:        createdOn,
		UpdatedOn:        createdOn,
	}
}

// splitActions turns a "|"-joined action list into a slice; "" yields nil so
// the JSON field is omitted, as real Azure returns empty lists.
func splitActions(joined string) []string {
	if joined == "" {
		return nil
	}

	return strings.Split(joined, "|")
}

// coreRoles lists the Azure built-in roles cloudemu seeds, with the
// fixed role-definition GUIDs and permissions Microsoft publishes in
// "Azure built-in roles" (learn.microsoft.com/azure/role-based-access-control/built-in-roles).
// The GUIDs are identical in every tenant, so IaC references them directly.
func coreRoles() []builtInRole {
	return []builtInRole{
		{"8e3af657-a8ff-443c-a75c-2fe8c4bcb635", "Owner",
			"Grants full access to manage all resources, including the ability to assign roles in Azure RBAC.",
			"*", "", ""},
		{"b24988ac-6180-42a0-ab88-20f7382dd24c", "Contributor",
			"Grants full access to manage all resources, but does not allow you to assign roles in Azure RBAC.",
			"*", "Microsoft.Authorization/*/Delete|Microsoft.Authorization/*/Write|" +
				"Microsoft.Authorization/elevateAccess/Action|Microsoft.Blueprint/blueprintAssignments/write|" +
				"Microsoft.Blueprint/blueprintAssignments/delete", ""},
		{"acdd72a7-3385-48ef-bd42-f606fba81ae7", "Reader",
			"View all resources, but does not allow you to make any changes.",
			"*/read", "", ""},
		{"18d7d88d-d35e-4fb5-a5c3-7773c20a72d9", "User Access Administrator",
			"Lets you manage user access to Azure resources.",
			"*/read|Microsoft.Authorization/*|" + actSupport, "", ""},
		{"b7e6dc6d-f1e8-4753-8033-0f276bb0955b", "Storage Blob Data Owner",
			"Provides full access to Azure Storage blob containers and data, including assigning POSIX access control.",
			actBlobContainers + "*|" + actBlobDelegation, "", actBlobContainers + "blobs/*"},
		{"ba92f5b4-2d11-453d-a403-e96b0029c9fe", "Storage Blob Data Contributor",
			"Allows for read, write and delete access to Azure Storage blob containers and data.",
			actBlobContainers + "delete|" + actBlobContainers + "read|" + actBlobContainers + "write|" + actBlobDelegation,
			"", actBlobContainers + "blobs/delete|" + actBlobContainers + "blobs/read|" + actBlobContainers +
				"blobs/write|" + actBlobContainers + "blobs/move/action|" + actBlobContainers + "blobs/add/action"},
		{"2a2b9908-6ea1-4ae2-8e65-a410df84e7d1", "Storage Blob Data Reader",
			"Allows for read access to Azure Storage blob containers and data.",
			actBlobContainers + "read|" + actBlobDelegation, "", actBlobContainers + "blobs/read"},
		{"974c5e8b-45b9-4653-ba55-5f855dd0fb88", "Storage Queue Data Contributor",
			"Allows for read, write, and delete access to Azure Storage queues and queue messages.",
			actQueues + "delete|" + actQueues + "read|" + actQueues + "write", "",
			actQueues + "messages/delete|" + actQueues + "messages/read|" + actQueues + "messages/write|" +
				actQueues + "messages/process/action"},
		{"00482a5a-887f-4fb3-b363-3b7fe8e74483", "Key Vault Administrator",
			"Perform all data plane operations on a key vault and all objects in it, including certificates, keys, and secrets.",
			kvManagementActions, "", "Microsoft.KeyVault/vaults/*"},
		{"4633458b-17de-408a-b874-0445c86b69e6", "Key Vault Secrets User",
			"Read secret contents. Only works for key vaults that use the 'Azure role-based access control' permission model.",
			"", "", "Microsoft.KeyVault/vaults/secrets/getSecret/action|Microsoft.KeyVault/vaults/secrets/readMetadata/action"},
		{"b86a8fe4-44ce-4948-aee5-eccb2c155cd7", "Key Vault Secrets Officer",
			"Perform any action on the secrets of a key vault, except manage permissions.",
			kvManagementActions, "", "Microsoft.KeyVault/vaults/secrets/*"},
		{"12338af0-0e69-4776-bea7-57ae8d297424", "Key Vault Crypto User",
			"Perform cryptographic operations using keys.",
			"", "", actKVKeys + "read|" + actKVKeys + "update/action|" + actKVKeys + "backup/action|" +
				actKVKeys + "encrypt/action|" + actKVKeys + "decrypt/action|" + actKVKeys + "wrap/action|" +
				actKVKeys + "unwrap/action|" + actKVKeys + "sign/action|" + actKVKeys + "verify/action"},
		{"7f951dda-4ed3-4680-a7ca-43fe172d538d", "AcrPull",
			"acr pull", "Microsoft.ContainerRegistry/registries/pull/read", "", ""},
		{"8311e382-0749-4cb8-b61a-304f252e45ec", "AcrPush",
			"acr push",
			"Microsoft.ContainerRegistry/registries/pull/read|Microsoft.ContainerRegistry/registries/push/write", "", ""},
		{"4abbcc35-e782-43d8-92c5-2d3f1bd2253f", "Azure Kubernetes Service Cluster User Role",
			"List cluster user credential action.",
			"Microsoft.ContainerService/managedClusters/listClusterUserCredential/action|" +
				"Microsoft.ContainerService/managedClusters/read", "", ""},
		{"4d97b98b-1d4f-4787-a291-c67834d212e7", "Network Contributor",
			"Lets you manage networks, but not access to them.",
			actAuthRead + "|" + actAlertRules + "|Microsoft.Network/*|" + actHealthRead + "|" + actDeployments + "|" +
				actRGRead + "|" + actSupport, "", ""},
		{"3913510d-42f4-4e42-8a64-420c390055eb", "Monitoring Metrics Publisher",
			"Enables publishing metrics against Azure resources.",
			"Microsoft.Insights/Register/Action|" + actSupport + "|" + actRGRead, "",
			"Microsoft.Insights/Metrics/Write|Microsoft.Insights/Telemetry/Write"},
		{"090c5cfd-751d-490a-894a-3ce6f1109419", "Azure Service Bus Data Owner",
			"Allows for full access to Azure Service Bus resources.",
			actSBAll, "", actSBAll},
		{"69a216fc-b8fb-44d8-bc22-1f3c2cd27a39", "Azure Service Bus Data Sender",
			"Allows for send access to Azure Service Bus resources.",
			actSBReads, "", "Microsoft.ServiceBus/*/send/action"},
		{"4f6d3b9b-027b-4f4c-9142-0e5a2a2247e0", "Azure Service Bus Data Receiver",
			"Allows for receive access to Azure Service Bus resources.",
			actSBReads, "", "Microsoft.ServiceBus/*/receive/action"},
		{"f526a384-b230-433a-b45c-95f59c4a2dec", "Azure Event Hubs Data Owner",
			"Allows for full access to Azure Event Hubs resources.",
			actEHAll, "", actEHAll},
		{"2b629674-e913-4c01-ae53-ef4638d8f975", "Azure Event Hubs Data Sender",
			"Allows send access to Azure Event Hubs resources.",
			"Microsoft.EventHub/*/eventhubs/read", "", "Microsoft.EventHub/*/send/action"},
		{"a638d3c7-ab3a-418d-83e6-5f17a39d4fde", "Azure Event Hubs Data Receiver",
			"Allows receive access to Azure Event Hubs resources.",
			"Microsoft.EventHub/*/eventhubs/consumergroups/read", "", "Microsoft.EventHub/*/receive/action"},
		{"a97b65f3-24c7-4388-baec-2e87135dc908", "Cognitive Services User",
			"Lets you read and list keys of Cognitive Services.",
			"Microsoft.CognitiveServices/*/read|Microsoft.CognitiveServices/accounts/listkeys/action|" +
				"Microsoft.Insights/alertRules/read|Microsoft.Insights/diagnosticSettings/read|" +
				"Microsoft.Insights/logDefinitions/read|Microsoft.Insights/metricdefinitions/read|" +
				"Microsoft.Insights/metrics/read|" + actHealthRead + "|Microsoft.Resources/deployments/operations/read|" +
				"Microsoft.Resources/subscriptions/operationresults/read|Microsoft.Resources/subscriptions/read|" +
				actRGRead + "|" + actSupport, "", "Microsoft.CognitiveServices/*"},
	}
}

const (
	// mgmtCommon is the read/deploy/support block most service Contributor
	// roles carry next to their service-specific actions.
	mgmtCommon = actAuthRead + "|" + actAlertRules + "|" + actHealthRead + "|" + actDeployments + "|" + actRGRead + "|" + actSupport

	actTables  = "Microsoft.Storage/storageAccounts/tableServices/tables/"
	actAKS     = "Microsoft.ContainerService/managedClusters/"
	actAppConf = "Microsoft.AppConfiguration/configurationStores/*/"
	actVMLogin = "Microsoft.Compute/virtualMachines/login/action"
	actVMSee   = "Microsoft.Network/publicIPAddresses/read|Microsoft.Network/virtualNetworks/read|Microsoft.Compute/virtualMachines/*/read"
)

// resourceRoles extends coreRoles with more of the commonly
// assigned built-in roles, again with Microsoft's fixed GUIDs and names. This
// part covers access administration, compute, storage and Key Vault.
func resourceRoles() []builtInRole {
	return []builtInRole{
		{"f58310d9-a9f6-439a-9e8d-f62e7b41a168", "Role Based Access Control Administrator",
			"Manage access to Azure resources by assigning roles using Azure RBAC.",
			"Microsoft.Authorization/roleAssignments/write|Microsoft.Authorization/roleAssignments/delete|*/read|" + actSupport, "", ""},
		{"9980e02c-c2be-4d73-94e8-173b1dc7cf3c", "Virtual Machine Contributor",
			"Create and manage virtual machines, manage disks, install and run software.",
			"Microsoft.Compute/virtualMachines/*|Microsoft.Compute/availabilitySets/*|Microsoft.Compute/disks/*|" +
				"Microsoft.Network/networkInterfaces/*|Microsoft.Network/virtualNetworks/read|" +
				"Microsoft.Network/virtualNetworks/subnets/join/action|" + mgmtCommon, "", ""},
		{"1c0163c0-47e6-4577-8991-ea5c82e286e4", "Virtual Machine Administrator Login",
			"View Virtual Machines in the portal and login as administrator.",
			actVMSee, "",
			actVMLogin + "|Microsoft.Compute/virtualMachines/loginAsAdmin/action"},
		{"fb879df8-f326-4884-b1cf-06f3ad86be52", "Virtual Machine User Login",
			"View Virtual Machines in the portal and login as a regular user.",
			actVMSee, "",
			actVMLogin},
		{"17d1049b-9a84-46fb-8f53-869881c3d3ab", "Storage Account Contributor",
			"Permits management of storage accounts. Provides access to the account key.",
			"Microsoft.Storage/storageAccounts/*|Microsoft.Insights/diagnosticSettings/*|" +
				"Microsoft.Network/virtualNetworks/subnets/joinViaServiceEndpoint/action|" + mgmtCommon, "", ""},
		{"19e7f393-937e-4f77-808e-94535e297925", "Storage Queue Data Reader",
			"Read and list Azure Storage queues and queue messages.",
			actQueues + "read", "", actQueues + "messages/read"},
		{"c6a89b2d-59bc-44d0-9896-0f6e12d7b80a", "Storage Queue Data Message Sender",
			"Add messages to an Azure Storage queue.", "", "", actQueues + "messages/add/action"},
		{"0a9a7e1f-b9d0-4cc4-a60d-0319b160aaa3", "Storage Table Data Contributor",
			"Allows for read, write and delete access to Azure Storage tables and entities.",
			actTables + "read|" + actTables + "write|" + actTables + "delete", "",
			actTables + "entities/read|" + actTables + "entities/write|" + actTables + "entities/delete|" +
				actTables + "entities/add/action|" + actTables + "entities/update/action"},
		{"76199698-9eea-4c19-bc75-cec21354c6b6", "Storage Table Data Reader",
			"Allows for read access to Azure Storage tables and entities.",
			actTables + "read", "", actTables + "entities/read"},
		{"21090545-7ca7-4776-b22c-e363652d74d2", "Key Vault Reader",
			"Read metadata of key vaults and its certificates, keys, and secrets.",
			kvManagementActions, "", "Microsoft.KeyVault/vaults/*/read|Microsoft.KeyVault/vaults/secrets/readMetadata/action"},
		{"14b46e9e-c2b7-41b4-b07b-48a6ebf60603", "Key Vault Crypto Officer",
			"Perform any action on the keys of a key vault, except manage permissions.",
			kvManagementActions, "", "Microsoft.KeyVault/vaults/keys/*|Microsoft.KeyVault/vaults/keyrotationpolicies/*"},
		{"a4417e6f-fecd-4de8-b567-7b0420556985", "Key Vault Certificates Officer",
			"Perform any action on the certificates of a key vault, except manage permissions.",
			kvManagementActions, "", "Microsoft.KeyVault/vaults/certificatecas/*|Microsoft.KeyVault/vaults/certificates/*|" +
				"Microsoft.KeyVault/vaults/certificatecontacts/write"},
		{"e147488a-f6f5-4113-8e2d-b22465e65bf6", "Key Vault Crypto Service Encryption User",
			"Read metadata of keys and perform wrap/unwrap operations.",
			"Microsoft.EventGrid/eventSubscriptions/write|Microsoft.EventGrid/eventSubscriptions/read|" +
				"Microsoft.EventGrid/eventSubscriptions/delete", "",
			actKVKeys + "read|" + actKVKeys + "wrap/action|" + actKVKeys + "unwrap/action"},
	}
}

// platformRoles holds the identity, monitoring, AKS, DNS and data
// service built-ins of the extended catalog.
func platformRoles() []builtInRole {
	return []builtInRole{
		{"f1a07417-d97a-45cb-824c-7a7467783830", "Managed Identity Operator",
			"Read and Assign User Assigned Identity.",
			"Microsoft.ManagedIdentity/userAssignedIdentities/*/read|Microsoft.ManagedIdentity/userAssignedIdentities/*/assign/action|" +
				actAuthRead + "|" + actHealthRead + "|" + actDeployments + "|" + actRGRead + "|" + actSupport, "", ""},
		{"e40ec5ca-96e0-45a2-b4ff-59039f2c2b59", "Managed Identity Contributor",
			"Create, Read, Update, and Delete User Assigned Identity.",
			"Microsoft.ManagedIdentity/userAssignedIdentities/read|Microsoft.ManagedIdentity/userAssignedIdentities/write|" +
				"Microsoft.ManagedIdentity/userAssignedIdentities/delete|" + mgmtCommon, "", ""},
		{"43d0d8ad-25c7-4714-9337-8ba259a9fe05", "Monitoring Reader",
			"Can read all monitoring data (metrics, logs, etc.).",
			"*/read|Microsoft.OperationalInsights/workspaces/search/action|" + actSupport, "", ""},
		{"749f88d5-cbae-40b8-bcfc-e573ddc772fa", "Monitoring Contributor",
			"Can read all monitoring data and update monitoring settings.",
			"*/read|Microsoft.Insights/*|Microsoft.AlertsManagement/*|Microsoft.OperationalInsights/workspaces/*|" + actSupport, "", ""},
		{"73c42c96-874c-492b-b04d-ab87d138a893", "Log Analytics Reader",
			"Log Analytics Reader can view and search all monitoring data as well as view monitoring settings.",
			"*/read|Microsoft.OperationalInsights/workspaces/search/action|" + actSupport, "", ""},
		{"92aaf0da-9dab-42b6-94a3-d43ce8d16293", "Log Analytics Contributor",
			"Log Analytics Contributor can read all monitoring data and edit monitoring settings.",
			"*/read|Microsoft.OperationalInsights/*|Microsoft.OperationsManagement/*|Microsoft.Insights/diagnosticSettings/*|" +
				actDeployments + "|" + actSupport, "", ""},
		{"0ab0b1a8-8aac-4efd-b8c2-3ee1fb270be8", "Azure Kubernetes Service Cluster Admin Role",
			"List cluster admin credential action.",
			actAKS + "listClusterAdminCredential/action|" + actAKS + "accessProfiles/listCredential/action|" + actAKS + "read", "", ""},
		{"b1ff04bb-8a4e-4dc4-8eb5-8693973ce19b", "Azure Kubernetes Service RBAC Cluster Admin",
			"Lets you manage all resources in the cluster.",
			actAuthRead + "|" + actRGRead + "|" + actAKS + "listClusterUserCredential/action", "", actAKS + "*"},
		{"3498e952-d568-435e-9b2c-8d77e338d7f7", "Azure Kubernetes Service RBAC Admin",
			"Lets you manage all resources under cluster/namespace, except update or delete resource quotas and namespaces.",
			actAuthRead + "|" + actRGRead, "", actAKS + "*"},
		{"a7ffa36f-339b-4b5c-8bdf-e2c188b2c0eb", "Azure Kubernetes Service RBAC Writer",
			"Allows read/write access to most objects in a namespace.",
			actAuthRead + "|" + actRGRead, "", actAKS + "*/read|" + actAKS + "*/write|" + actAKS + "*/delete"},
		{"7f6c6a51-bcf8-42ba-9220-52d62157d7db", "Azure Kubernetes Service RBAC Reader",
			"Allows read-only access to see most objects in a namespace.",
			actAuthRead + "|" + actRGRead, "", actAKS + "*/read"},
		{"befefa01-2a29-4197-83a8-272ff33ce314", "DNS Zone Contributor",
			"Lets you manage DNS zones and record sets in Azure DNS, but does not let you control who has access to them.",
			"Microsoft.Network/dnsZones/*|" + mgmtCommon, "", ""},
		{"b12aa53e-6015-4669-85d0-8515ebb3ae7f", "Private DNS Zone Contributor",
			"Lets you manage private DNS zone resources, but not the virtual networks they are linked to.",
			"Microsoft.Network/privateDnsZones/*|Microsoft.Network/privateDnsOperationResults/*|" +
				"Microsoft.Network/privateDnsOperationStatuses/*|Microsoft.Network/virtualNetworks/read|" +
				"Microsoft.Network/virtualNetworks/join/action|" + mgmtCommon, "", ""},
		{"5ae67dd6-50cb-40e7-96ff-dc2bfa4b606b", "App Configuration Data Owner",
			"Allows full access to App Configuration data.", "", "", actAppConf + "read|" + actAppConf + "write|" + actAppConf + "delete"},
		{"516239f1-63e1-4d78-a4de-a74fb236a071", "App Configuration Data Reader",
			"Allows read access to App Configuration data.", "", "", actAppConf + "read"},
		{"5bd9cd88-fe45-4216-938b-f97437e15450", "DocumentDB Account Contributor",
			"Lets you manage Azure Cosmos DB accounts, but not access to them.",
			"Microsoft.DocumentDb/databaseAccounts/*|Microsoft.Insights/diagnosticSettings/*|" + mgmtCommon,
			"Microsoft.DocumentDB/databaseAccounts/dataTransferJobs/*", ""},
		{"5e0bd9bd-7b93-4f28-af87-19fc36ad61bd", "Cognitive Services OpenAI User",
			"Read access to view files, models, deployments. The ability to create completion and embedding calls.",
			"Microsoft.CognitiveServices/*/read|Microsoft.Authorization/roleAssignments/read|Microsoft.Authorization/roleDefinitions/read",
			"", "Microsoft.CognitiveServices/accounts/OpenAI/*"},
	}
}
