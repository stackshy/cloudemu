package eventgrid

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	topicTypesPath        = "/providers/Microsoft.EventGrid/topicTypes"
	topicTypeResourceType = "Microsoft.EventGrid/topicTypes"
	eventTypeResourceType = "Microsoft.EventGrid/topicTypes/eventTypes"
	resourcesProvider     = "Microsoft.Resources"
	segEventTypes         = "eventTypes"
	regionalResource      = "RegionalResource"
	globalResource        = "GlobalResource"
	scopeResource         = "Resource"
)

// topicTypeSpec describes one tenant-level topic type: the Azure source that
// can feed a system topic, and the event types it publishes.
type topicTypeSpec struct {
	name, provider, displayName, description, regionType, scope, sourceFormat string
	eventTypes                                                                []string
}

// topicTypeCatalog is the set of topic types the emulator reports. It covers
// the sources whose events the emulator produces or that system topics are
// commonly created for.
func topicTypeCatalog() []topicTypeSpec {
	const res = "/subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}/providers/"

	rmEvents := []string{
		"Microsoft.Resources.ResourceWriteSuccess", "Microsoft.Resources.ResourceWriteFailure", "Microsoft.Resources.ResourceWriteCancel",
		"Microsoft.Resources.ResourceDeleteSuccess", "Microsoft.Resources.ResourceDeleteFailure", "Microsoft.Resources.ResourceDeleteCancel",
		"Microsoft.Resources.ResourceActionSuccess", "Microsoft.Resources.ResourceActionFailure", "Microsoft.Resources.ResourceActionCancel",
	}

	return []topicTypeSpec{
		{"Microsoft.ContainerRegistry.Registries", "Microsoft.ContainerRegistry", "Azure Container Registry",
			"Azure Container Registry service events.",
			regionalResource, scopeResource, res + "Microsoft.ContainerRegistry/registries/{registryName}",
			[]string{"Microsoft.ContainerRegistry.ImagePushed", "Microsoft.ContainerRegistry.ImageDeleted",
				"Microsoft.ContainerRegistry.ChartPushed", "Microsoft.ContainerRegistry.ChartDeleted"}},
		{"Microsoft.EventHub.Namespaces", "Microsoft.EventHub", "Event Hubs Namespace", "Microsoft Event Hubs service events.",
			regionalResource, scopeResource, res + "Microsoft.EventHub/namespaces/{namespaceName}",
			[]string{"Microsoft.EventHub.CaptureFileCreated"}},
		{"Microsoft.KeyVault.vaults", "Microsoft.KeyVault", "Key Vaults", "Microsoft Key Vault service events.",
			regionalResource, scopeResource, res + "Microsoft.KeyVault/vaults/{vaultName}",
			[]string{"Microsoft.KeyVault.CertificateNewVersionCreated", "Microsoft.KeyVault.CertificateNearExpiry",
				"Microsoft.KeyVault.CertificateExpired", "Microsoft.KeyVault.KeyNewVersionCreated", "Microsoft.KeyVault.KeyNearExpiry",
				"Microsoft.KeyVault.KeyExpired", "Microsoft.KeyVault.SecretNewVersionCreated", "Microsoft.KeyVault.SecretNearExpiry",
				"Microsoft.KeyVault.SecretExpired", "Microsoft.KeyVault.VaultAccessPolicyChanged"}},
		{"Microsoft.Resources.ResourceGroups", resourcesProvider, "Resource Groups", "Resource management events under a resource group.",
			globalResource, "ResourceGroup", "/subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}", rmEvents},
		{"Microsoft.Resources.Subscriptions", resourcesProvider, "Azure Subscriptions",
			"Resource management events under an Azure subscription.",
			globalResource, "AzureSubscription", "/subscriptions/{subscriptionId}", rmEvents},
		{"Microsoft.ServiceBus.Namespaces", "Microsoft.ServiceBus", "Service Bus Namespaces", "Service Bus events.",
			regionalResource, scopeResource, res + "Microsoft.ServiceBus/namespaces/{namespaceName}",
			[]string{"Microsoft.ServiceBus.ActiveMessagesAvailableWithNoListeners",
				"Microsoft.ServiceBus.DeadletterMessagesAvailableWithNoListeners",
				"Microsoft.ServiceBus.ActiveMessagesAvailablePeriodicNotifications",
				"Microsoft.ServiceBus.DeadletterMessagesAvailablePeriodicNotifications"}},
		{"Microsoft.Storage.StorageAccounts", "Microsoft.Storage", "Storage Accounts", "Microsoft Storage service events.",
			regionalResource, scopeResource, res + "Microsoft.Storage/storageAccounts/{storageAccountName}",
			[]string{"Microsoft.Storage.BlobCreated", "Microsoft.Storage.BlobDeleted", "Microsoft.Storage.BlobRenamed",
				"Microsoft.Storage.DirectoryCreated", "Microsoft.Storage.DirectoryDeleted", "Microsoft.Storage.DirectoryRenamed",
				"Microsoft.Storage.BlobTierChanged", "Microsoft.Storage.AsyncOperationInitiated"}},
	}
}

type topicTypeJSON struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Type       string              `json:"type"`
	Properties topicTypeProperties `json:"properties"`
}

type topicTypeProperties struct {
	Provider                 string   `json:"provider"`
	DisplayName              string   `json:"displayName"`
	Description              string   `json:"description"`
	ResourceRegionType       string   `json:"resourceRegionType"`
	ProvisioningState        string   `json:"provisioningState"`
	SourceResourceFormat     string   `json:"sourceResourceFormat"`
	SupportedScopesForSource []string `json:"supportedScopesForSource"`
}

type eventTypeJSON struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Type       string              `json:"type"`
	Properties eventTypeProperties `json:"properties"`
}

type eventTypeProperties struct {
	DisplayName    string `json:"displayName"`
	Description    string `json:"description"`
	SchemaURL      string `json:"schemaUrl"`
	IsInDefaultSet bool   `json:"isInDefaultSet"`
}

func (t *topicTypeSpec) toJSON() topicTypeJSON {
	return topicTypeJSON{
		ID:   strings.TrimPrefix(topicTypesPath, "/") + "/" + t.name,
		Name: t.name,
		Type: topicTypeResourceType,
		Properties: topicTypeProperties{
			Provider: t.provider, DisplayName: t.displayName, Description: t.description,
			ResourceRegionType: t.regionType, ProvisioningState: systemTopicProvisioningState,
			SourceResourceFormat: t.sourceFormat, SupportedScopesForSource: []string{t.scope},
		},
	}
}

// isTopicTypesPath reports whether path addresses the tenant-level topic type
// catalog: /providers/Microsoft.EventGrid/topicTypes[/{t}[/eventTypes]].
func isTopicTypesPath(path string) bool {
	p := strings.TrimRight(path, "/")

	return strings.EqualFold(p, topicTypesPath) ||
		len(p) > len(topicTypesPath) && strings.EqualFold(p[:len(topicTypesPath)+1], topicTypesPath+"/")
}

// findTopicType returns the catalog entry named name (case-insensitive), or nil.
func findTopicType(catalog []topicTypeSpec, name string) *topicTypeSpec {
	for i := range catalog {
		if strings.EqualFold(catalog[i].name, name) {
			return &catalog[i]
		}
	}

	return nil
}

// serveTopicTypes serves TopicTypes List, Get and ListEventTypes.
func serveTopicTypes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	rest := strings.Trim(strings.TrimRight(r.URL.Path, "/")[len(topicTypesPath):], "/")
	parts := strings.Split(rest, "/")

	catalog := topicTypeCatalog()

	if rest == "" {
		out := make([]topicTypeJSON, 0, len(catalog))
		for i := range catalog {
			out = append(out, catalog[i].toJSON())
		}

		writeList(w, out)

		return
	}

	spec := findTopicType(catalog, parts[0])
	if spec == nil || len(parts) > 2 || len(parts) == 2 && !strings.EqualFold(parts[1], segEventTypes) {
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "The topic type '"+parts[0]+"' was not found."))
		return
	}

	if len(parts) == 1 {
		azurearm.WriteJSON(w, http.StatusOK, spec.toJSON())
		return
	}

	out := make([]eventTypeJSON, 0, len(spec.eventTypes))
	for _, et := range spec.eventTypes {
		out = append(out, eventTypeJSON{
			ID:   strings.TrimPrefix(topicTypesPath, "/") + "/" + spec.name + "/" + segEventTypes + "/" + et,
			Name: et,
			Type: eventTypeResourceType,
			Properties: eventTypeProperties{
				DisplayName: displayNameOf(et), Description: displayNameOf(et) + " event.",
				SchemaURL: "tbd", IsInDefaultSet: true,
			},
		})
	}

	writeList(w, out)
}

// displayNameOf turns Microsoft.Storage.BlobCreated into "Blob Created".
func displayNameOf(eventType string) string {
	short := eventType[strings.LastIndex(eventType, ".")+1:]

	var b strings.Builder

	for i, c := range short {
		if i > 0 && c >= 'A' && c <= 'Z' {
			b.WriteByte(' ')
		}

		b.WriteRune(c)
	}

	return b.String()
}
