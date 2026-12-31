package driver

// EventGrid is what Azure Event Grid adds to the portable driver: the resources
// that have no event bus behind them, the topic keys, the namespaces and the
// Resource Manager events.
type EventGrid interface {
	EventGridDomains
	EventGridSystemTopics
	EventGridTopicTypes
	EventGridScopedSubscriptions
	EventGridTopicKeys
	EventGridTopicTags
	EventGridNamespaces
	EventGridNamespaceQueues
	EventGridResourceEvents
}
