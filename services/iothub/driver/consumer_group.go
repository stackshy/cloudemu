package driver

import (
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	// eventsEndpoint is the fixed built-in endpoint segment consumer groups nest
	// under (.../IotHubs/{hub}/eventHubEndpoints/events/ConsumerGroups/{name}).
	eventsEndpoint = "events"
	// consumerGroupType is the ARM resource type of a consumer group.
	consumerGroupType = ProviderNamespace + "/" + HubType + "/EventHubEndpoints/ConsumerGroups"
)

// ConsumerGroup is a stored event-hub consumer group nested under a hub's
// built-in "events" endpoint. Its etag is minted once at create and stays stable.
type ConsumerGroup struct {
	Subscription  string `json:"subscription"`
	ResourceGroup string `json:"resourceGroup"`
	HubName       string `json:"hubName"`
	Name          string `json:"name"`
	Etag          string `json:"etag"`
}

// ARMID returns the fully-qualified ARM resource id of the consumer group nested
// under its parent hub's events endpoint.
func (c *ConsumerGroup) ARMID() string {
	return idgen.AzureID(c.Subscription, c.ResourceGroup, ProviderNamespace, HubType, c.HubName) +
		"/eventHubEndpoints/" + eventsEndpoint + "/ConsumerGroups/" + c.Name
}

// ARMType returns the consumer group's ARM resource type.
func (*ConsumerGroup) ARMType() string {
	return consumerGroupType
}
