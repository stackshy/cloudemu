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

// EventGridBatches knows how large a batch of published events may be.
type EventGridBatches interface {
	// CheckBatchSize refuses a batch of size bytes that is over the limit.
	CheckBatchSize(size int) error
}
