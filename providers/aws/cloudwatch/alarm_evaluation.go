package cloudwatch

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/metricstore"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// dynamoDBNamespace alarms ignore missing data unless told otherwise. See
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/alarms-and-missing-data.html.
const dynamoDBNamespace = "AWS/DynamoDB"

// alarmNotice is one state change waiting to be published: its EventBridge
// event and the message for its SNS topics. It is built under alarmMu and
// published after the lock is released, so a subscriber or rule target that
// calls back into this mock cannot deadlock.
type alarmNotice struct {
	event   *alarmStateEvent
	topics  []string
	message string
}

// Tick evaluates every alarm that is due at now, drops metric data past its
// retention, and reports whether it changed any state. It has the Tickable
// signature of the shared scheduler seam. Reads already evaluate lazily, so
// nothing has to call it.
func (m *Mock) Tick(_ context.Context, now time.Time) bool {
	changed := m.evaluateDue(context.Background(), now)

	return m.metrics.Compact(now) || changed
}

// TickPhase runs the alarms after the services that publish metrics in the same tick.
func (*Mock) TickPhase() int { return config.TickPhaseMonitor }

// evaluateDue evaluates each alarm whose evaluation interval has passed since
// it was last evaluated, updates the composites above the alarms that changed,
// and releases held composite actions whose suppressor period has ended. It
// reports whether any alarm changed state.
func (m *Mock) evaluateDue(ctx context.Context, now time.Time) bool {
	var (
		notices []*alarmNotice
		changed []string
		watched []*alarmData
	)

	if len(m.sources) > 0 {
		watched = slices.Collect(maps.Values(m.alarms.All()))
	}

	src := m.readAlarmSources(ctx, watched...)

	m.alarmMu.Lock()

	for _, a := range m.alarms.All() {
		if !alarmeval.Due(a.LastEvaluatedAt, now, alarmeval.EvaluationInterval(alarmPeriod(a), a.EvaluationPeriods)) ||
			!m.sourcesRead(&src, a) {
			continue
		}

		if n := m.evaluateStoredLocked(a, &src, now); n != nil {
			notices = append(notices, n)
			changed = append(changed, a.Name)
		}
	}

	composites := m.settleLocked(changed, now)
	notices = append(notices, composites...)
	notices = append(notices, m.expireSuppressionLocked(now)...)

	m.alarmMu.Unlock()

	m.publish(ctx, notices...)

	return len(changed) > 0 || len(composites) > 0
}

// evaluateMetricAlarms evaluates, right away, every alarm on one of the given
// metrics, and then the composites above the alarms that changed.
// PutMetricData calls it so new data shows up without waiting for the next
// interval.
func (m *Mock) evaluateMetricAlarms(ctx context.Context, metrics map[metricstore.Metric]bool) {
	now := m.opts.Clock.Now()

	var (
		notices []*alarmNotice
		changed []string
		watched []*alarmData
	)

	for _, name := range m.metrics.Watchers(metrics) {
		if a, ok := m.alarms.Get(name); ok {
			watched = append(watched, a)
		}
	}

	src := m.readAlarmSources(ctx, watched...)

	m.alarmMu.Lock()

	for _, name := range m.metrics.Watchers(metrics) {
		a, ok := m.alarms.Get(name)
		if !ok || !m.sourcesRead(&src, a) {
			continue
		}

		if n := m.evaluateStoredLocked(a, &src, now); n != nil {
			notices = append(notices, n)
			changed = append(changed, a.Name)
		}
	}

	notices = append(notices, m.settleLocked(changed, now)...)

	m.alarmMu.Unlock()

	m.publish(ctx, notices...)
}

// lowSampleIgnore is the EvaluateLowSampleCountPercentile value that keeps a
// percentile alarm's state while samples are few.
const lowSampleIgnore = "ignore"

// alarmParams projects an alarm's thresholds onto the shared evaluator's Params.
func alarmParams(alarm *alarmData) alarmeval.Params {
	p := alarmeval.Params{
		Period:                 alarmPeriod(alarm),
		EvaluationPeriods:      alarm.EvaluationPeriods,
		DatapointsToAlarm:      alarm.DatapointsToAlarm,
		Stat:                   alarm.Stat,
		ExtendedStatistic:      alarm.ExtendedStatistic,
		LowSampleIgnore:        alarm.EvaluateLowSampleCountPercentile == lowSampleIgnore,
		ComparisonOperator:     alarm.ComparisonOperator,
		Threshold:              alarm.Threshold,
		TreatMissingData:       alarm.TreatMissingData,
		IgnoreMissingByDefault: alarm.Namespace == dynamoDBNamespace,
		ExtendedRange:          true,
	}

	// PutMetricAlarm checks the time zone, so a failure here can only come
	// from an edited snapshot. UTC is the documented default.
	if w := alarm.EvaluationWindow; w != nil && w.WallClock {
		p.WallClock = true

		if loc, err := alarmeval.ParseTimezone(w.Timezone); err == nil {
			p.Location = loc
		}
	}

	return p
}

// evaluateLocked evaluates one alarm at now and applies the result. The
// caller holds alarmMu. It returns the notice to publish, or nil.
func (m *Mock) evaluateLocked(alarm *alarmData, src *sourced, now time.Time) *alarmNotice {
	params := alarmParams(alarm)
	at := params.EvaluationTime(now)

	filtered := m.alarmDatums(alarm, src, &params, at)
	out := alarmeval.EvaluateWindow(filtered, &params, at)

	alarm.LastEvaluatedAt = now

	if out.Retain {
		return nil
	}

	return m.transitionLocked(alarm, out.State, out.Reason, evaluationReasonData(filtered, &params, at), now)
}

// evaluateStoredLocked evaluates a stored alarm on a private copy and stores
// the copy. The caller holds alarmMu.
func (m *Mock) evaluateStoredLocked(a *alarmData, src *sourced, now time.Time) *alarmNotice {
	next := a.Clone()
	n := m.evaluateLocked(next, src, now)
	m.alarms.Set(next.Name, next)

	return n
}

// evaluationReasonData is the stateReasonData of a metric-driven transition.
// It is a small subset of what CloudWatch sends.
func evaluationReasonData(datums []driver.MetricDatum, p *alarmeval.Params, now time.Time) string {
	data := struct {
		Version          string    `json:"version"`
		QueryDate        string    `json:"queryDate"`
		StartDate        string    `json:"startDate"`
		Statistic        string    `json:"statistic,omitempty"`
		Period           int       `json:"period"`
		RecentDatapoints []float64 `json:"recentDatapoints"`
		RecentLower      []float64 `json:"recentLowerThresholds,omitempty"`
		RecentUpper      []float64 `json:"recentUpperThresholds,omitempty"`
		Threshold        *float64  `json:"threshold,omitempty"`
	}{
		Version:          "1.0",
		QueryDate:        now.UTC().Format(reasonDataTimeFormat),
		StartDate:        alarmeval.EvaluatedStart(datums, p, now).UTC().Format(reasonDataTimeFormat),
		Statistic:        reasonStatistic(p),
		Period:           p.Period,
		RecentDatapoints: alarmeval.RecentDatapoints(datums, p, now),
	}

	// An anomaly alarm reports its band edges instead of a threshold.
	if alarmeval.IsBandOperator(p.ComparisonOperator) {
		data.RecentLower, data.RecentUpper = alarmeval.RecentBand(datums, p, now)
	} else {
		threshold := p.Threshold
		data.Threshold = &threshold
	}

	b, err := json.Marshal(data)
	if err != nil {
		return ""
	}

	return string(b)
}

// reasonStatistic is the statistic stateReasonData names: the extended
// statistic when the alarm uses one.
func reasonStatistic(p *alarmeval.Params) string {
	if p.ExtendedStatistic != "" {
		return p.ExtendedStatistic
	}

	return p.Stat
}

// transitionLocked moves an alarm to newState. Nothing happens when the state
// is unchanged: the reason, the timestamps and the history all describe the
// last transition, and actions and events fire only on a change. The caller
// holds alarmMu. It returns the notice to publish, or nil.
func (m *Mock) transitionLocked(alarm *alarmData, newState, reason, reasonData string, now time.Time) *alarmNotice {
	oldState := alarm.State
	if oldState == newState {
		return nil
	}

	m.appendHistory(alarm, newState, reason, reasonData, now)

	prev := eventState(alarm.State, alarm.StateReason, alarm.StateReasonData, alarm.StateUpdatedTimestamp)

	alarm.State = newState
	alarm.StateReason = reason
	alarm.StateReasonData = reasonData
	alarm.StateUpdatedTimestamp = now
	alarm.StateTransitionedTimestamp = now

	// The event is sent even when actions are disabled.
	notice := &alarmNotice{event: stateEventLocked(alarm, prev)}
	notice.topics, notice.message = m.actionTopics(alarm, oldState, newState, now)

	return notice
}

// appendHistory records one alarm state transition in the history log.
// It runs before the alarm is updated, so alarm still holds the old state.
func (m *Mock) appendHistory(alarm *alarmData, newState, reason, reasonData string, now time.Time) {
	m.appendHistoryEntry(alarm.Name, alarm.State, newState, reason, alarm.StateReasonData, reasonData, now)
}

// appendHistoryEntry records one state transition of a metric or composite
// alarm.
func (m *Mock) appendHistoryEntry(name, oldState, newState, reason, oldData, newData string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.history = append(m.history, driver.AlarmHistoryEntry{
		AlarmName:          name,
		Timestamp:          now,
		OldState:           oldState,
		NewState:           newState,
		HistoryItemType:    historyStateUpdate,
		Reason:             fmt.Sprintf("Transition from %s to %s: %s", oldState, newState, reason),
		OldStateReasonData: oldData,
		NewStateReasonData: newData,
	})
}

// actionTopics returns the SNS topics and message for a state change. There
// are no topics when no publisher is wired, actions are disabled, or the new
// state has no SNS actions. Other action ARNs (Auto Scaling, EC2) are stored
// but not fired.
func (m *Mock) actionTopics(a *alarmData, oldState, newState string, now time.Time) (topics []string, message string) {
	if m.sns == nil || !a.ActionsEnabled {
		return nil, ""
	}

	topics = snsTopics(stateActions(newState, a.AlarmActions, a.OKActions, a.InsufficientDataActions))
	if len(topics) == 0 {
		return nil, ""
	}

	return topics, m.alarmNotification(a, oldState, newState, now)
}

// stateActions picks the action list of a state.
func stateActions(state string, alarmActions, okActions, insufficientActions []string) []string {
	switch state {
	case stateAlarm:
		return alarmActions
	case stateOK:
		return okActions
	default:
		return insufficientActions
	}
}

// snsTopics keeps the actions that are SNS topic ARNs.
func snsTopics(actions []string) []string {
	var topics []string

	for _, arn := range actions {
		if strings.HasPrefix(arn, snsTopicARNPrefix) {
			topics = append(topics, arn)
		}
	}

	return topics
}

// publish sends each notice's event to EventBridge and its message to its SNS
// topics. Callers must not hold alarmMu or mu, because a subscriber or rule
// target may call straight back into this mock.
func (m *Mock) publish(ctx context.Context, notices ...*alarmNotice) {
	for _, n := range notices {
		if n == nil {
			continue
		}

		m.emitEvent(ctx, n.event)

		for _, arn := range n.topics {
			_ = m.sns.PublishExternal(context.Background(), arn, n.message)
		}
	}
}

// alarmNotification renders the JSON body CloudWatch publishes to an SNS topic
// on a state change. It mirrors the real notification's key fields so a
// subscriber (e.g. an SQS queue) receives a recognizable alarm payload.
func (m *Mock) alarmNotification(a *alarmData, oldState, newState string, now time.Time) string {
	payload := map[string]any{
		"AlarmName":        a.Name,
		"AlarmDescription": a.AlarmDescription,
		"AWSAccountId":     m.opts.AccountID,
		"Region":           m.opts.Region,
		"NewStateValue":    newState,
		"NewStateReason":   a.StateReason,
		"OldStateValue":    oldState,
		"StateChangeTime":  now.UTC().Format(time.RFC3339),
		"Trigger":          notificationTrigger(a),
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return ""
	}

	return string(body)
}
