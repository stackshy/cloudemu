package servicebus

import (
	"math"
	"time"
)

const (
	statusDisabled        = "Disabled"
	statusSendDisabled    = "SendDisabled"
	statusReceiveDisabled = "ReceiveDisabled"

	maxLockDuration     = 5 * time.Minute
	minAutoDeleteOnIdle = 5 * time.Minute
	minDupWindow        = 20 * time.Second
	maxDupWindow        = 7 * 24 * time.Hour

	// maxSQLExpression is the longest SQL filter or action, in characters.
	maxSQLExpression = 1024
)

// entityLimits are the settings queues, topics and subscriptions share. A nil
// pointer or empty string marks a setting the entity lacks or the caller
// omitted.
type entityLimits struct {
	status           *string
	lockDuration     string
	autoDeleteOnIdle string
	dupWindow        string
	maxDeliveryCount int32
}

// checkEntityLimits rejects values outside the documented ranges and
// normalizes the status casing, defaulting it to Active.
// https://learn.microsoft.com/rest/api/servicebus/controlplane/queues/create-or-update
func checkEntityLimits(l *entityLimits) error {
	status, ok := canonical(*l.status, statusActive, statusActive, statusDisabled, statusSendDisabled, statusReceiveDisabled)
	if !ok {
		return badRequest("The value '%s' is not valid for status. Allowed values are Active, Disabled, SendDisabled and ReceiveDisabled.",
			*l.status)
	}

	*l.status = status

	if l.maxDeliveryCount < 0 {
		return badRequest("The value %d is not valid for maxDeliveryCount. It must be at least 1.", l.maxDeliveryCount)
	}

	for _, d := range []struct {
		name, value string
		low, high   time.Duration
	}{
		{"lockDuration", l.lockDuration, time.Second, maxLockDuration},
		{"autoDeleteOnIdle", l.autoDeleteOnIdle, minAutoDeleteOnIdle, math.MaxInt64},
		{"duplicateDetectionHistoryTimeWindow", l.dupWindow, minDupWindow, maxDupWindow},
	} {
		if err := checkDuration(d.name, d.value, d.low, d.high); err != nil {
			return err
		}
	}

	return nil
}

// checkDuration rejects an ISO 8601 duration outside [low, high]. Forms the
// parser does not cover (fractions, months) and the unlimited sentinel are left
// alone, since their size is unknown here.
func checkDuration(name, value string, low, high time.Duration) error {
	secs := ttlSecondsFromISO(value)
	if secs == 0 {
		return nil
	}

	// Compare in seconds: a very long duration overflows time.Duration.
	if int64(secs) < int64(low/time.Second) || int64(secs) > int64(high/time.Second) {
		return badRequest("The value '%s' is not valid for %s: it is outside the allowed range.", value, name)
	}

	return nil
}

// checkFixed rejects a change to a property that is set only at creation.
func checkFixed(entity, property string, was, now bool) error {
	if was == now {
		return nil
	}

	return tierError("The value for the '%s' property of an existing %s cannot be changed.", property, entity)
}

func checkQueueLimits(p *queueProperties, existing *queueRecord) error {
	if err := checkEntityLimits(&entityLimits{
		status: &p.Status, lockDuration: p.LockDuration, autoDeleteOnIdle: p.AutoDeleteOnIdle,
		dupWindow: p.DuplicateDetectionHistoryTimeWindow, maxDeliveryCount: p.MaxDeliveryCount,
	}); err != nil || existing == nil {
		return err
	}

	if err := checkFixed("Queue", "RequiresSession", existing.Props.RequiresSession, p.RequiresSession); err != nil {
		return err
	}

	return checkFixed("Queue", "RequiresDuplicateDetection",
		existing.Props.RequiresDuplicateDetection, p.RequiresDuplicateDetection)
}

func checkTopicLimits(p *topicProperties, existing *topicRecord) error {
	if err := checkEntityLimits(&entityLimits{
		status: &p.Status, autoDeleteOnIdle: p.AutoDeleteOnIdle, dupWindow: p.DuplicateDetectionHistoryTimeWindow,
	}); err != nil || existing == nil {
		return err
	}

	return checkFixed("Topic", "RequiresDuplicateDetection",
		existing.Props.RequiresDuplicateDetection, p.RequiresDuplicateDetection)
}

func checkSubscriptionLimits(p *subscriptionProperties, existing *subscriptionRecord) error {
	if err := checkEntityLimits(&entityLimits{
		status: &p.Status, lockDuration: p.LockDuration, autoDeleteOnIdle: p.AutoDeleteOnIdle,
		maxDeliveryCount: p.MaxDeliveryCount,
	}); err != nil || existing == nil {
		return err
	}

	return checkFixed("Subscription", "RequiresSession", existing.Props.RequiresSession, p.RequiresSession)
}

// checkRuleLimits enforces the SQL filter and action length quota.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-quotas
func checkRuleLimits(p *ruleProperties) error {
	if (p.SQLFilter != nil && len(p.SQLFilter.SQLExpression) > maxSQLExpression) ||
		(p.Action != nil && len(p.Action.SQLExpression) > maxSQLExpression) {
		return badRequest("The SQL expression is longer than the maximum of %d characters.", maxSQLExpression)
	}

	return nil
}
