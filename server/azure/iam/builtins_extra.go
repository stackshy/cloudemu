package iam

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

// extraBuiltInRoles extends builtInRoleCatalog with more of the commonly
// assigned built-in roles, again with Microsoft's fixed GUIDs and names. This
// part covers access administration, compute, storage and Key Vault.
func extraBuiltInRoles() []builtInRole {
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

// extraPlatformBuiltInRoles holds the identity, monitoring, AKS, DNS and data
// service built-ins of the extended catalog.
func extraPlatformBuiltInRoles() []builtInRole {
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
