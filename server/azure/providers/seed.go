package providers

import "github.com/stackshy/cloudemu/v2/providers/azure/rpregistration"

// defaultProviders returns the seed catalog of resource providers the
// emulator serves. The resourceTypes lists are representative (the types
// cloudemu actually backs for each namespace), not the full Azure surface.
// Initial registrationState mirrors the real defaults: the always-on control
// namespaces are Registered, the rest start NotRegistered and are registered
// by a Register call or on first use.
func defaultProviders() []providerEntry {
	regional := []string{"eastus", "westus", "westeurope"}
	global := []string{"global"}

	return []providerEntry{
		newProvider("Microsoft.Resources", rpregistration.StateRegistered, global,
			"resourceGroups", "subscriptions", "tenants", "providers", "deployments", "deployments/operations", "tags"),
		newProvider("Microsoft.Authorization", rpregistration.StateRegistered, global,
			"roleDefinitions", "roleAssignments", "locks"),
		newProvider("Microsoft.Insights", rpregistration.StateRegistered, regional,
			"components", "metricAlerts", "diagnosticSettings"),
		newProvider("Microsoft.Compute", rpregistration.StateRegistered, regional,
			"virtualMachines", "disks", "snapshots", "images", "sshPublicKeys",
			"availabilitySets", "proximityPlacementGroups", "diskEncryptionSets",
			"hostGroups", "hostGroups/hosts", "capacityReservationGroups", "capacityReservationGroups/capacityReservations",
			"galleries", "galleries/images", "galleries/images/versions"),
		newProvider("Microsoft.Network", rpregistration.StateRegistered, regional,
			"virtualNetworks", "networkSecurityGroups", "networkInterfaces",
			"publicIPAddresses", "loadBalancers", "dnsZones", "applicationSecurityGroups"),
		newProvider("Microsoft.Storage", rpregistration.StateRegistered, regional, "storageAccounts"),
		newProvider("Microsoft.Sql", rpregistration.StateNotRegistered, regional, "servers", "servers/databases"),
		newProvider("Microsoft.KeyVault", rpregistration.StateNotRegistered, regional, "vaults"),
		newProvider("Microsoft.DocumentDB", rpregistration.StateNotRegistered, regional,
			"databaseAccounts", "cassandraClusters"),
		newProvider("Microsoft.ServiceBus", rpregistration.StateNotRegistered, regional, "namespaces"),
		newProvider("Microsoft.ManagedIdentity", rpregistration.StateNotRegistered, regional, "userAssignedIdentities"),
		newProvider("Microsoft.ContainerService", rpregistration.StateNotRegistered, regional, "managedClusters"),
		newProvider("Microsoft.ContainerRegistry", rpregistration.StateNotRegistered, regional, "registries"),
		newProvider("Microsoft.ContainerInstance", rpregistration.StateNotRegistered, regional, "containerGroups"),
		newProvider("Microsoft.Cache", rpregistration.StateNotRegistered, regional, "redis"),
		newProvider("Microsoft.EventGrid", rpregistration.StateNotRegistered, regional, "topics"),
		newProvider("Microsoft.OperationalInsights", rpregistration.StateNotRegistered, regional, "workspaces"),
		newProvider("Microsoft.App", rpregistration.StateNotRegistered, regional,
			"managedEnvironments", "containerApps", "jobs"),
		newProvider("Microsoft.Web", rpregistration.StateNotRegistered, regional, "sites"),
		newProvider("Microsoft.NotificationHubs", rpregistration.StateNotRegistered, regional, "namespaces"),
		newProvider("Microsoft.DBforPostgreSQL", rpregistration.StateNotRegistered, regional,
			"flexibleServers", "serverGroupsv2"),
		newProvider("Microsoft.DBforMySQL", rpregistration.StateNotRegistered, regional, "flexibleServers"),
		newProvider("Microsoft.Databricks", rpregistration.StateNotRegistered, regional, "workspaces"),
	}
}

// newProvider builds a providerEntry whose resource types all share locs.
func newProvider(namespace, state string, locs []string, types ...string) providerEntry {
	rts := make([]resourceType, 0, len(types))
	for _, t := range types {
		rts = append(rts, resourceType{name: t, locations: locs})
	}

	return providerEntry{namespace: namespace, resourceTypes: rts, state: state}
}
