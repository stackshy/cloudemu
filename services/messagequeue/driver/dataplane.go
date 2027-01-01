package driver

// AzureEntityEndpoint is where the messages of a Service Bus queue or
// subscription are, with the entity settings a client of it needs.
type AzureEntityEndpoint struct {
	URL           string
	DeadLetterURL string
	LockSeconds   int
	// TTLSeconds is the default message time to live, 0 for none.
	TTLSeconds       int
	MaxMessageSizeKB int64
}

// AzureEntityResolver finds the Service Bus entity a data-plane address names.
// An empty namespace searches them all, in name order. The methods are plain
// lookups a router makes for every request, not API calls, so they take no
// context and no interceptor sees them.
type AzureEntityResolver interface {
	HasNamespace(name string) bool
	ResolveNamespace(name string) (AzureNamespaceRef, error)
	ResolveQueue(namespace, queue string) (AzureEntityEndpoint, bool)
	// ResolveTopic reports whether the topic exists and its maximum message size.
	ResolveTopic(namespace, topic string) (maxMessageSizeKB int64, ok bool)
	ResolveSubscription(namespace, topic, subscription string) (AzureEntityEndpoint, bool)
	// ResolveSessionEntity finds the queue, or the subscription when that is
	// not empty, or answers NotFound.
	ResolveSessionEntity(namespace, entity, subscription string) (AzureEntityEndpoint, error)
	// CheckTopicReceive refuses a receive that names a topic and no
	// subscription.
	CheckTopicReceive() error
}

// ShorterTTL returns the shorter of two times to live in seconds, where 0 is
// none.
func ShorterTTL(a, b int) int {
	if a == 0 || b == 0 {
		return max(a, b)
	}

	return min(a, b)
}
