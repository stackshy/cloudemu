package servicebus

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/sqlfilter"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.AzureSubscriptionRules = (*Mock)(nil)

const (
	defaultRuleName = "$Default"
	// matchAllExpression is the SQL filter of a rule created without a filter.
	matchAllExpression = "1=1"
	// sqlCompatibilityLevel is the fixed compatibility level Azure reports.
	sqlCompatibilityLevel = 20

	filterTypeSQL         = "SqlFilter"
	filterTypeCorrelation = "CorrelationFilter"

	// maxSQLExpression is the longest SQL filter or action, in characters.
	maxSQLExpression = 1024
)

// PutRule creates or replaces a rule.
func (m *Mock) PutRule(
	_ context.Context, sub *driver.AzureSubscriptionRef, name string, in *driver.AzureRuleSettings,
) (*driver.AzureRule, error) {
	if err := checkRuleName(name); err != nil {
		return nil, err
	}

	if err := checkRuleLimits(in); err != nil {
		return nil, err
	}

	rule := normalizeRule(in)

	if err := m.editSubscription(sub, func(rec *subscriptionRecord) {
		name = entityKey(rec.Rules, name)
		rec.Rules[name] = rule
	}); err != nil {
		return nil, err
	}

	return m.rule(sub, name, rule), nil
}

// rule returns a rule of sub with the names of its topic and subscription as
// they were created.
func (m *Mock) rule(sub *driver.AzureSubscriptionRef, name string, settings *driver.AzureRuleSettings) *driver.AzureRule {
	topic, subscription := m.storedNames(sub.Namespace, sub.Topic, sub.Name)

	return &driver.AzureRule{Name: name, Topic: topic, Subscription: subscription, Settings: *settings.Clone()}
}

// editSubscription is editNamespace for a subscription. A missing parent reads
// as a missing subscription.
func (m *Mock) editSubscription(sub *driver.AzureSubscriptionRef, fn func(rec *subscriptionRecord)) error {
	err := m.editTopic(sub.Namespace, sub.Topic, func(_ *namespaceState, t *topicRecord) error {
		rec, ok := t.Subs[entityKey(t.Subs, sub.Name)]
		if !ok {
			return subscriptionNotFound(sub.Name)
		}

		fn(rec)

		return nil
	})
	if err != nil {
		return subscriptionNotFound(sub.Name)
	}

	return nil
}

// GetRule returns a rule.
func (m *Mock) GetRule(_ context.Context, sub *driver.AzureSubscriptionRef, name string) (*driver.AzureRule, error) {
	rec, err := m.getSubscriptionRecord(sub)
	if err != nil {
		return nil, err
	}

	name = entityKey(rec.Rules, name)

	rule, ok := rec.Rules[name]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "rule not found: %s", name)
	}

	return m.rule(sub, name, rule), nil
}

// ListRules lists the rules of a subscription by name.
func (m *Mock) ListRules(_ context.Context, sub *driver.AzureSubscriptionRef) ([]driver.AzureRule, error) {
	rec, err := m.getSubscriptionRecord(sub)
	if err != nil {
		return nil, err
	}

	out := make([]driver.AzureRule, 0, len(rec.Rules))
	for _, name := range slices.Sorted(maps.Keys(rec.Rules)) {
		out = append(out, *m.rule(sub, name, rec.Rules[name]))
	}

	return out, nil
}

// DeleteRule deletes a rule.
func (m *Mock) DeleteRule(ctx context.Context, sub *driver.AzureSubscriptionRef, name string) (existed bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub.Namespace.Subscription, sub.Namespace.ResourceGroup,
		"Microsoft.ServiceBus/namespaces/topics/subscriptions/rules",
		sub.Namespace.Name, sub.Topic, sub.Name, name)

	err = m.editSubscription(sub, func(rec *subscriptionRecord) {
		name = entityKey(rec.Rules, name)
		_, existed = rec.Rules[name]
		delete(rec.Rules, name)
	})

	return existed, err
}

// normalizeRule returns a copy of in with the filter defaults Azure reports.
func normalizeRule(in *driver.AzureRuleSettings) *driver.AzureRuleSettings {
	out := in.Clone()
	if out.Action == nil {
		out.Action = &driver.AzureSQLExpression{}
	}

	switch {
	case out.FilterType == "" && out.CorrelationFilter != nil:
		out.FilterType = filterTypeCorrelation
	case out.FilterType == "":
		out.FilterType = filterTypeSQL
	}

	if out.FilterType == filterTypeSQL {
		if out.SQLFilter == nil {
			out.SQLFilter = &driver.AzureSQLExpression{Expression: matchAllExpression}
		}

		out.SQLFilter.CompatibilityLevel = sqlCompatibilityLevel
		out.CorrelationFilter = nil
	}

	if out.FilterType == filterTypeCorrelation && out.CorrelationFilter == nil {
		out.CorrelationFilter = &driver.AzureCorrelationFilter{}
	}

	return out
}

func checkRuleName(name string) error {
	if !validRuleName(name) {
		return badRequest("The rule name '%s' is invalid. %s", name, invalidSubRuleNameMsg)
	}

	return nil
}

// checkRuleLimits enforces the SQL filter and action length quota.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-quotas
func checkRuleLimits(s *driver.AzureRuleSettings) error {
	if s.FilterType != "" && s.FilterType != filterTypeSQL && s.FilterType != filterTypeCorrelation {
		return cerrors.Newf(cerrors.Unimplemented, "unsupported rule filter type: %s", s.FilterType)
	}

	if (s.SQLFilter != nil && len(s.SQLFilter.Expression) > maxSQLExpression) ||
		(s.Action != nil && len(s.Action.Expression) > maxSQLExpression) {
		return badRequest("The SQL expression is longer than the maximum of %d characters.", maxSQLExpression)
	}

	return nil
}

// filterMessage is the message a rule filter sees: the sender's system
// properties and its application properties. A string application property
// travels double-quoted, and the quotes are not part of its value.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-rest-message-properties
func filterMessage(in *driver.SendMessageInput) *sqlfilter.Message {
	custom := make(map[string]string, len(in.Attributes))

	for k, v := range in.Attributes {
		if inner, ok := strings.CutPrefix(v, `"`); ok {
			if inner, ok = strings.CutSuffix(inner, `"`); ok {
				v = strings.ReplaceAll(inner, `\"`, `"`)
			}
		}

		custom[k] = v
	}

	sys := in.SystemProperties

	return &sqlfilter.Message{
		MessageID:        sys["MessageId"],
		CorrelationID:    sys["CorrelationId"],
		Label:            sys["Label"],
		To:               sys["To"],
		ReplyTo:          sys["ReplyTo"],
		SessionID:        sys["SessionId"],
		ReplyToSessionID: sys["ReplyToSessionId"],
		ContentType:      sys["ContentType"],
		Custom:           custom,
	}
}

// rulesMatch reports whether a message matches at least one of a
// subscription's rules. Real Service Bus combines every filter-only rule with
// OR (https://learn.microsoft.com/azure/service-bus-messaging/topic-filters);
// rule actions that annotate or copy the message are not applied. A
// subscription whose rules were all deleted imposes no filter.
func rulesMatch(rules map[string]*driver.AzureRuleSettings, msg *sqlfilter.Message) bool {
	if len(rules) == 0 {
		return true
	}

	for _, rule := range rules {
		if ruleMatches(rule, msg) {
			return true
		}
	}

	return false
}

func ruleMatches(rule *driver.AzureRuleSettings, msg *sqlfilter.Message) bool {
	if rule.FilterType == filterTypeCorrelation {
		return correlationMatches(rule.CorrelationFilter, msg)
	}

	return rule.SQLFilter == nil || sqlfilter.Match(rule.SQLFilter.Expression, msg)
}

// correlationMatches implements CorrelationFilter matching: every field the
// filter sets must equal the message's corresponding property (logical AND);
// unset fields impose no constraint. String comparison is case-sensitive, per
// the docs. User-defined Properties are matched against the message's custom
// application properties.
func correlationMatches(f *driver.AzureCorrelationFilter, p *sqlfilter.Message) bool {
	if f == nil {
		return true
	}

	pairs := [...][2]string{
		{f.CorrelationID, p.CorrelationID},
		{f.MessageID, p.MessageID},
		{f.Label, p.Label},
		{f.To, p.To},
		{f.ReplyTo, p.ReplyTo},
		{f.SessionID, p.SessionID},
		{f.ReplyToSessionID, p.ReplyToSessionID},
		{f.ContentType, p.ContentType},
	}

	for _, pair := range pairs {
		want, got := pair[0], pair[1]
		if want != "" && want != got {
			return false
		}
	}

	for name, want := range f.Properties {
		if got, ok := p.Property(name); !ok || got != want {
			return false
		}
	}

	return true
}
