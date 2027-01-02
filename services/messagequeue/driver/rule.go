package driver

import "context"

// AzureSubscriptionRef names a topic subscription.
type AzureSubscriptionRef struct {
	Namespace AzureNamespaceRef
	Topic     string
	Name      string
}

// AzureSQLExpression is a rule's SQL filter or action.
type AzureSQLExpression struct {
	Expression         string
	CompatibilityLevel int
	RequiresPreprocess bool
}

// AzureCorrelationFilter matches a message whose properties equal every field
// that is set.
type AzureCorrelationFilter struct {
	CorrelationID    string
	MessageID        string
	To               string
	ReplyTo          string
	Label            string
	SessionID        string
	ReplyToSessionID string
	ContentType      string
	Properties       map[string]string
}

// AzureRuleSettings are the action and filter of a rule. An empty FilterType is
// a CorrelationFilter when one is set and a SqlFilter otherwise.
type AzureRuleSettings struct {
	Action            *AzureSQLExpression
	FilterType        string
	SQLFilter         *AzureSQLExpression
	CorrelationFilter *AzureCorrelationFilter
}

// AzureRule is a filter rule of a topic subscription. A message is delivered
// when any rule matches it. Topic and Subscription are the names of its parents
// as they were created, whatever casing the caller used.
type AzureRule struct {
	Name         string
	Topic        string
	Subscription string
	Settings     AzureRuleSettings
}

// AzureSubscriptionRules is the optional Service Bus subscription rule surface.
type AzureSubscriptionRules interface {
	PutRule(ctx context.Context, sub *AzureSubscriptionRef, name string, in *AzureRuleSettings) (*AzureRule, error)
	GetRule(ctx context.Context, sub *AzureSubscriptionRef, name string) (*AzureRule, error)
	ListRules(ctx context.Context, sub *AzureSubscriptionRef) ([]AzureRule, error)
	// DeleteRule reports whether the rule existed.
	DeleteRule(ctx context.Context, sub *AzureSubscriptionRef, name string) (existed bool, err error)
}
