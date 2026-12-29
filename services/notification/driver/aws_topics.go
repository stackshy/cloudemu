package driver

import "context"

// SNSTagger is an OPTIONAL capability, discovered by type assertion: it changes
// the tags of an AWS SNS topic.
type SNSTagger interface {
	TagTopic(ctx context.Context, topicName string, tags map[string]string) error
	UntagTopic(ctx context.Context, topicName string, keys []string) error
}

// SNSTopics is an OPTIONAL capability, discovered by type assertion: what only
// AWS SNS has: subscription attributes, confirmation, topic permissions and
// data protection policies.
type SNSTopics interface {
	GetSubscription(ctx context.Context, subscriptionARN string) (*SubscriptionInfo, error)
	SetSubscriptionAttribute(ctx context.Context, subscriptionARN, name, value string) error
	ConfirmSubscription(ctx context.Context, topicName, token string) (*SubscriptionInfo, error)
	AddTopicPermission(ctx context.Context, topicName, label string, accountIDs, actions []string) error
	RemoveTopicPermission(ctx context.Context, topicName, label string) error
	PutDataProtectionPolicy(ctx context.Context, topicName, policy string) error
	GetDataProtectionPolicy(ctx context.Context, topicName string) (string, error)
}
