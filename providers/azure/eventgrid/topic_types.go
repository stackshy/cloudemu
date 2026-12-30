package eventgrid

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	regionalResource = "RegionalResource"
	globalResource   = "GlobalResource"
	scopeResource    = "Resource"

	resourcesProvider = "Microsoft.Resources"
)

// ListTopicTypes returns the topic types the emulator knows.
func (*Mock) ListTopicTypes(context.Context) ([]driver.EventGridTopicType, error) {
	return topicTypeCatalog(), nil
}

// GetTopicType returns one topic type. The case of its name does not matter.
func (*Mock) GetTopicType(_ context.Context, name string) (*driver.EventGridTopicType, error) {
	catalog := topicTypeCatalog()
	for i := range catalog {
		if strings.EqualFold(catalog[i].Name, name) {
			return &catalog[i], nil
		}
	}

	return nil, errors.New(errors.NotFound, "The topic type '"+name+"' was not found.")
}

// topicTypeCatalog holds the sources whose events the emulator produces or
// that system topics are commonly created for.
func topicTypeCatalog() []driver.EventGridTopicType {
	const res = "/subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}/providers/"

	rmEvents := []string{
		"Microsoft.Resources.ResourceWriteSuccess", "Microsoft.Resources.ResourceWriteFailure", "Microsoft.Resources.ResourceWriteCancel",
		"Microsoft.Resources.ResourceDeleteSuccess", "Microsoft.Resources.ResourceDeleteFailure", "Microsoft.Resources.ResourceDeleteCancel",
		"Microsoft.Resources.ResourceActionSuccess", "Microsoft.Resources.ResourceActionFailure", "Microsoft.Resources.ResourceActionCancel",
	}

	return []driver.EventGridTopicType{
		{
			Name:         "Microsoft.ContainerRegistry.Registries",
			Provider:     "Microsoft.ContainerRegistry",
			DisplayName:  "Azure Container Registry",
			Description:  "Azure Container Registry service events.",
			RegionType:   regionalResource,
			Scope:        scopeResource,
			SourceFormat: res + "Microsoft.ContainerRegistry/registries/{registryName}",
			EventTypes: []string{"Microsoft.ContainerRegistry.ImagePushed", "Microsoft.ContainerRegistry.ImageDeleted",
				"Microsoft.ContainerRegistry.ChartPushed", "Microsoft.ContainerRegistry.ChartDeleted"},
		},
		{
			Name:         "Microsoft.EventHub.Namespaces",
			Provider:     "Microsoft.EventHub",
			DisplayName:  "Event Hubs Namespace",
			Description:  "Microsoft Event Hubs service events.",
			RegionType:   regionalResource,
			Scope:        scopeResource,
			SourceFormat: res + "Microsoft.EventHub/namespaces/{namespaceName}",
			EventTypes:   []string{"Microsoft.EventHub.CaptureFileCreated"},
		},
		{
			Name:         "Microsoft.KeyVault.vaults",
			Provider:     "Microsoft.KeyVault",
			DisplayName:  "Key Vaults",
			Description:  "Microsoft Key Vault service events.",
			RegionType:   regionalResource,
			Scope:        scopeResource,
			SourceFormat: res + "Microsoft.KeyVault/vaults/{vaultName}",
			EventTypes: []string{"Microsoft.KeyVault.CertificateNewVersionCreated", "Microsoft.KeyVault.CertificateNearExpiry",
				"Microsoft.KeyVault.CertificateExpired", "Microsoft.KeyVault.KeyNewVersionCreated", "Microsoft.KeyVault.KeyNearExpiry",
				"Microsoft.KeyVault.KeyExpired", "Microsoft.KeyVault.SecretNewVersionCreated", "Microsoft.KeyVault.SecretNearExpiry",
				"Microsoft.KeyVault.SecretExpired", "Microsoft.KeyVault.VaultAccessPolicyChanged"},
		},
		{
			Name:         "Microsoft.Resources.ResourceGroups",
			Provider:     resourcesProvider,
			DisplayName:  "Resource Groups",
			Description:  "Resource management events under a resource group.",
			RegionType:   globalResource,
			Scope:        "ResourceGroup",
			SourceFormat: "/subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}",
			EventTypes:   rmEvents,
		},
		{
			Name:         "Microsoft.Resources.Subscriptions",
			Provider:     resourcesProvider,
			DisplayName:  "Azure Subscriptions",
			Description:  "Resource management events under an Azure subscription.",
			RegionType:   globalResource,
			Scope:        "AzureSubscription",
			SourceFormat: "/subscriptions/{subscriptionId}",
			EventTypes:   rmEvents,
		},
		{
			Name:         "Microsoft.ServiceBus.Namespaces",
			Provider:     "Microsoft.ServiceBus",
			DisplayName:  "Service Bus Namespaces",
			Description:  "Service Bus events.",
			RegionType:   regionalResource,
			Scope:        scopeResource,
			SourceFormat: res + "Microsoft.ServiceBus/namespaces/{namespaceName}",
			EventTypes: []string{"Microsoft.ServiceBus.ActiveMessagesAvailableWithNoListeners",
				"Microsoft.ServiceBus.DeadletterMessagesAvailableWithNoListeners",
				"Microsoft.ServiceBus.ActiveMessagesAvailablePeriodicNotifications",
				"Microsoft.ServiceBus.DeadletterMessagesAvailablePeriodicNotifications"},
		},
		{
			Name:         "Microsoft.Storage.StorageAccounts",
			Provider:     "Microsoft.Storage",
			DisplayName:  "Storage Accounts",
			Description:  "Microsoft Storage service events.",
			RegionType:   regionalResource,
			Scope:        scopeResource,
			SourceFormat: res + "Microsoft.Storage/storageAccounts/{storageAccountName}",
			EventTypes: []string{"Microsoft.Storage.BlobCreated", "Microsoft.Storage.BlobDeleted", "Microsoft.Storage.BlobRenamed",
				"Microsoft.Storage.DirectoryCreated", "Microsoft.Storage.DirectoryDeleted", "Microsoft.Storage.DirectoryRenamed",
				"Microsoft.Storage.BlobTierChanged", "Microsoft.Storage.AsyncOperationInitiated"},
		},
	}
}
