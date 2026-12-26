package providers

import "github.com/stackshy/cloudemu/v2/services/rpregistration/driver"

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
		newProvider("Microsoft.Resources", driver.StateRegistered, global,
			"resourceGroups", "subscriptions", "tenants", "providers", "deployments", "deployments/operations", "tags"),
		newProvider("Microsoft.Authorization", driver.StateRegistered, global,
			"roleDefinitions", "roleAssignments", "locks"),
		newProvider("Microsoft.Insights", driver.StateRegistered, regional,
			"components", "metricAlerts", "diagnosticSettings"),
		newProvider("Microsoft.Compute", driver.StateRegistered, regional,
			"virtualMachines", "disks", "snapshots", "images", "sshPublicKeys",
			"availabilitySets", "proximityPlacementGroups", "diskEncryptionSets",
			"hostGroups", "hostGroups/hosts", "capacityReservationGroups", "capacityReservationGroups/capacityReservations",
			"galleries", "galleries/images", "galleries/images/versions"),
		newProvider("Microsoft.Network", driver.StateRegistered, regional,
			"virtualNetworks", "networkSecurityGroups", "networkInterfaces",
			"publicIPAddresses", "loadBalancers", "dnsZones", "applicationSecurityGroups"),
		newProvider("Microsoft.Storage", driver.StateRegistered, regional, "storageAccounts"),
		newProvider("Microsoft.Sql", driver.StateNotRegistered, regional, "servers", "servers/databases"),
		newProvider("Microsoft.KeyVault", driver.StateNotRegistered, regional, "vaults"),
		newProvider("Microsoft.DocumentDB", driver.StateNotRegistered, regional,
			"databaseAccounts", "cassandraClusters"),
		newProvider("Microsoft.ServiceBus", driver.StateNotRegistered, regional, "namespaces"),
		newProvider("Microsoft.ManagedIdentity", driver.StateNotRegistered, regional, "userAssignedIdentities"),
		newProvider("Microsoft.ContainerService", driver.StateNotRegistered, regional, "managedClusters"),
		newProvider("Microsoft.ContainerRegistry", driver.StateNotRegistered, regional, "registries"),
		newProvider("Microsoft.ContainerInstance", driver.StateNotRegistered, regional, "containerGroups"),
		newProvider("Microsoft.Cache", driver.StateNotRegistered, regional, "redis"),
		newProvider("Microsoft.EventGrid", driver.StateNotRegistered, regional, "topics"),
		newProvider("Microsoft.OperationalInsights", driver.StateNotRegistered, regional, "workspaces"),
		newProvider("Microsoft.App", driver.StateNotRegistered, regional,
			"managedEnvironments", "containerApps", "jobs"),
		newProvider("Microsoft.Web", driver.StateNotRegistered, regional, "sites"),
		newProvider("Microsoft.NotificationHubs", driver.StateNotRegistered, regional, "namespaces"),
		newProvider("Microsoft.DBforPostgreSQL", driver.StateNotRegistered, regional,
			"flexibleServers", "serverGroupsv2"),
		newProvider("Microsoft.DBforMySQL", driver.StateNotRegistered, regional, "flexibleServers"),
		newProvider("Microsoft.Databricks", driver.StateNotRegistered, regional, "workspaces"),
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
