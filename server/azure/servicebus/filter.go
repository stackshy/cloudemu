package servicebus

import mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"

// ruleProperties is the ARM JSON shape of a rule's filter and action. The two
// types below mirror their driver types field by field.
type ruleProperties struct {
	Action            *sqlExpression     `json:"action,omitempty"`
	FilterType        string             `json:"filterType,omitempty"`
	SQLFilter         *sqlExpression     `json:"sqlFilter,omitempty"`
	CorrelationFilter *correlationFilter `json:"correlationFilter,omitempty"`
}

type sqlExpression struct {
	Expression         string `json:"sqlExpression,omitempty"`
	CompatibilityLevel int    `json:"compatibilityLevel,omitempty"`
	RequiresPreprocess bool   `json:"requiresPreprocessing,omitempty"`
}

type correlationFilter struct {
	CorrelationID    string            `json:"correlationId,omitempty"`
	MessageID        string            `json:"messageId,omitempty"`
	To               string            `json:"to,omitempty"`
	ReplyTo          string            `json:"replyTo,omitempty"`
	Label            string            `json:"label,omitempty"`
	SessionID        string            `json:"sessionId,omitempty"`
	ReplyToSessionID string            `json:"replyToSessionId,omitempty"`
	ContentType      string            `json:"contentType,omitempty"`
	Properties       map[string]string `json:"properties,omitempty"`
}

func toRuleSettings(p *ruleProperties) *mqdriver.AzureRuleSettings {
	return &mqdriver.AzureRuleSettings{
		Action:            (*mqdriver.AzureSQLExpression)(p.Action),
		FilterType:        p.FilterType,
		SQLFilter:         (*mqdriver.AzureSQLExpression)(p.SQLFilter),
		CorrelationFilter: (*mqdriver.AzureCorrelationFilter)(p.CorrelationFilter),
	}
}

func toRuleProperties(s *mqdriver.AzureRuleSettings) ruleProperties {
	return ruleProperties{
		Action:            (*sqlExpression)(s.Action),
		FilterType:        s.FilterType,
		SQLFilter:         (*sqlExpression)(s.SQLFilter),
		CorrelationFilter: (*correlationFilter)(s.CorrelationFilter),
	}
}
