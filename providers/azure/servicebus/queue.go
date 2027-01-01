package servicebus

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

var _ driver.AzureNamespaceQueues = (*Mock)(nil)

const (
	// defaultMaxDeliveryCount is Service Bus' default for queues/subscriptions.
	defaultMaxDeliveryCount = 10
	// defaultMaxSizeMB is the default entity size for Standard tier.
	defaultMaxSizeMB = 1024

	defaultLockDuration = "PT1M"
	maxTimeToLive       = "P10675199DT2H48M5.4775807S"
	// defaultDupDetectionISO is Service Bus' default duplicate-detection history
	// time window (10 minutes) for queues and topics that omit it.
	defaultDupDetectionISO = "PT10M"
	// basicMaxTTL is the default and longest message TTL on the Basic tier.
	basicMaxTTL = "P14D"

	standardMaxMessageKB = 256
	premiumMinMessageKB  = 1024
	premiumMaxMessageKB  = 102400

	statusActive          = "Active"
	statusDisabled        = "Disabled"
	statusSendDisabled    = "SendDisabled"
	statusReceiveDisabled = "ReceiveDisabled"

	maxLockDuration     = 5 * time.Minute
	minAutoDeleteOnIdle = 5 * time.Minute
	minDupWindow        = 20 * time.Second
	maxDupWindow        = 7 * 24 * time.Hour

	// deadLetterSuffix names an entity's dead-letter sub-queue.
	deadLetterSuffix = "/$DeadLetterQueue"
)

// Settings SetQueueAttributes takes for a Service Bus entity, also the names
// Azure's error messages use.
const (
	attrVisibilityTimeout      = "VisibilityTimeout"
	attrMaxDeliveryCount       = "MaxDeliveryCount"
	attrDeadLetterOnExpiration = "DeadLetterOnExpiration"
	attrDupDetectionWindow     = "DuplicateDetectionWindow"
	propRequiresSession        = "RequiresSession"
	propRequiresDupDetect      = "RequiresDuplicateDetection"
)

// queueRecord is a stored queue. Its messages are in the store at URL, those
// it dead-letters in the one at DeadLetterURL.
type queueRecord struct {
	URL           string
	DeadLetterURL string
	Settings      driver.AzureQueueSettings
	AuthRules     map[string]*authRuleRecord
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (m *Mock) queue(ctx context.Context, name string, rec *queueRecord) *driver.AzureQueue {
	return &driver.AzureQueue{
		Name: name, URL: rec.URL, DeadLetterURL: rec.DeadLetterURL, Settings: rec.Settings.Clone(),
		Counts: m.entityCounts(ctx, rec.URL, rec.DeadLetterURL), CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt,
	}
}

// PutNamespaceQueue creates a queue with its message stores, or replaces its
// settings and keeps its messages.
func (m *Mock) PutNamespaceQueue(
	ctx context.Context, ns driver.AzureNamespaceRef, name string, in *driver.AzureQueueSettings,
) (*driver.AzureQueue, error) {
	var out *driver.AzureQueue

	err := m.editNamespace(ns, func(st *namespaceState) error {
		if hasKeyFold(st.Topics, name) {
			return cerrors.Newf(cerrors.AlreadyExists, "entity already exists: %s", name)
		}

		settings := in.Clone()
		rec, existed := st.Queues[name]

		if err := cmp.Or(checkQueueTier(st, &settings), checkQueueLimits(&settings, rec)); err != nil {
			return err
		}

		fillQueueDefaults(&settings)

		now := m.opts.Clock.Now().UTC()
		cfg := &driver.QueueConfig{
			Name:                       st.Name + "/" + name,
			VisibilityTimeout:          lockDurationSeconds(settings.LockDuration),
			DeadLetterOnExpiration:     settings.DeadLetteringOnExpiration,
			RequiresDuplicateDetection: settings.RequiresDuplicateDetection,
			DuplicateDetectionWindow:   dupDetectionWindow(settings.DuplicateDetectionHistoryTimeWindow),
			RequiresSession:            settings.RequiresSession,
		}

		if !existed {
			rec = &queueRecord{AuthRules: map[string]*authRuleRecord{}, CreatedAt: now}
			st.Queues[name] = rec
		}

		var err error

		rec.URL, rec.DeadLetterURL, err = m.putStores(ctx, rec.URL, rec.DeadLetterURL, cfg, int(settings.MaxDeliveryCount))
		if err != nil {
			return err
		}

		rec.Settings, rec.UpdatedAt = settings, now
		out = m.queue(ctx, name, rec)

		return nil
	})

	return out, err
}

// GetNamespaceQueue returns a queue with its live message counts.
func (m *Mock) GetNamespaceQueue(ctx context.Context, ns driver.AzureNamespaceRef, name string) (*driver.AzureQueue, error) {
	st, err := m.getNamespace(ns)
	if err != nil {
		return nil, err
	}

	rec, ok := st.Queues[name]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "queue not found: %s", name)
	}

	return m.queue(ctx, name, rec), nil
}

// ListNamespaceQueues lists the queues of a namespace by name.
func (m *Mock) ListNamespaceQueues(ctx context.Context, ns driver.AzureNamespaceRef) ([]driver.AzureQueue, error) {
	st, err := m.getNamespace(ns)
	if err != nil {
		return nil, err
	}

	out := make([]driver.AzureQueue, 0, len(st.Queues))
	for _, name := range slices.Sorted(maps.Keys(st.Queues)) {
		out = append(out, *m.queue(ctx, name, st.Queues[name]))
	}

	return out, nil
}

// DeleteNamespaceQueue deletes a queue with its messages.
func (m *Mock) DeleteNamespaceQueue(ctx context.Context, ns driver.AzureNamespaceRef, name string) (existed bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ns.Subscription, ns.ResourceGroup, "Microsoft.ServiceBus/namespaces/queues", ns.Name, name)

	err = m.editNamespace(ns, func(st *namespaceState) error {
		rec, ok := st.Queues[name]
		if !ok {
			return nil
		}

		existed = true

		delete(st.Queues, name)
		m.deleteStores(ctx, rec.URL, rec.DeadLetterURL)

		return nil
	})

	return existed, err
}

func fillQueueDefaults(s *driver.AzureQueueSettings) {
	s.LockDuration = cmp.Or(s.LockDuration, defaultLockDuration)
	s.DefaultMessageTimeToLive = cmp.Or(s.DefaultMessageTimeToLive, maxTimeToLive)
	s.MaxDeliveryCount = cmp.Or(s.MaxDeliveryCount, defaultMaxDeliveryCount)
	s.MaxSizeInMegabytes = cmp.Or(s.MaxSizeInMegabytes, defaultMaxSizeMB)
	s.AutoDeleteOnIdle = cmp.Or(s.AutoDeleteOnIdle, maxTimeToLive)
	s.DuplicateDetectionHistoryTimeWindow = cmp.Or(s.DuplicateDetectionHistoryTimeWindow, defaultDupDetectionISO)

	if s.EnableBatchedOperations == nil {
		s.EnableBatchedOperations = ptrOf(true)
	}
}

// putStores creates the message store of a queue or subscription and that of
// its $DeadLetterQueue, which shares the entity's lock duration. When the
// entity has them (url is set) it carries the changed settings to them, so
// that, for example, a lower maxDeliveryCount dead-letters at the new limit.
func (m *Mock) putStores(
	ctx context.Context, url, dlqURL string, cfg *driver.QueueConfig, maxDelivery int,
) (newURL, newDLQURL string, err error) {
	if url != "" {
		prev, ok := m.queues.Get(url)
		if !ok {
			return "", "", cerrors.Newf(cerrors.NotFound, "queue %q not found", url)
		}

		if _, ok := m.queues.Get(dlqURL); !ok {
			return "", "", cerrors.Newf(cerrors.NotFound, "queue %q not found", dlqURL)
		}

		prevAttrs := snapshotQueueAttrs(prev)

		if setErr := m.SetQueueAttributes(ctx, url, storeSettings(cfg, maxDelivery)); setErr != nil {
			return "", "", setErr
		}

		if setErr := m.SetQueueAttributes(ctx, dlqURL, map[string]int{attrVisibilityTimeout: cfg.VisibilityTimeout}); setErr != nil {
			_ = m.SetQueueAttributes(ctx, url, prevAttrs)
			return "", "", setErr
		}

		return url, dlqURL, nil
	}

	dlq, err := m.CreateQueue(ctx, driver.QueueConfig{Name: cfg.Name + deadLetterSuffix, VisibilityTimeout: cfg.VisibilityTimeout})
	if err != nil {
		return "", "", err
	}

	cfg.DeadLetterQueue = &driver.DeadLetterConfig{TargetQueueURL: dlq.URL, MaxReceiveCount: maxDelivery}

	info, err := m.CreateQueue(ctx, *cfg)
	if err != nil {
		m.deleteStores(ctx, dlq.URL)

		return "", "", err
	}

	return info.URL, dlq.URL, nil
}

// storeSettings is a store's configuration in the int-only form
// SetQueueAttributes takes.
func storeSettings(cfg *driver.QueueConfig, maxDelivery int) map[string]int {
	return map[string]int{
		attrVisibilityTimeout:      cfg.VisibilityTimeout,
		attrMaxDeliveryCount:       maxDelivery,
		attrDeadLetterOnExpiration: boolToInt(cfg.DeadLetterOnExpiration),
		propRequiresSession:        boolToInt(cfg.RequiresSession),
		propRequiresDupDetect:      boolToInt(cfg.RequiresDuplicateDetection),
		attrDupDetectionWindow:     int(cfg.DuplicateDetectionWindow / time.Second),
	}
}

func snapshotQueueAttrs(qd *queueData) map[string]int {
	attrs := map[string]int{
		attrVisibilityTimeout:      qd.visibilityTimeout,
		attrDeadLetterOnExpiration: boolToInt(qd.deadLetterOnExpiration),
		propRequiresSession:        boolToInt(qd.requiresSession),
		propRequiresDupDetect:      boolToInt(qd.requiresDupDetection),
		attrDupDetectionWindow:     int(qd.dupDetectionWindow / time.Second),
	}
	if qd.dlqConfig != nil {
		attrs[attrMaxDeliveryCount] = qd.dlqConfig.MaxReceiveCount
	}

	return attrs
}

func hasKeyFold[V any](m map[string]V, name string) bool {
	for k := range m {
		if strings.EqualFold(k, name) {
			return true
		}
	}

	return false
}

// boolToInt encodes a bool as 0/1 for the int-only SetQueueAttributes map.
func boolToInt(b bool) int {
	if b {
		return 1
	}

	return 0
}

// deleteStores drops message stores with their messages. A store that is
// already gone is fine.
func (m *Mock) deleteStores(ctx context.Context, urls ...string) {
	for _, url := range urls {
		_ = m.DeleteQueue(ctx, url)
	}
}

// entityCounts reads an entity's live message counts from its stores. Active
// messages are the deliverable and the locked ones; scheduled messages are
// those not yet enqueued.
func (m *Mock) entityCounts(ctx context.Context, url, dlqURL string) driver.AzureMessageCounts {
	var c driver.AzureMessageCounts

	if a, err := m.GetQueueAttributes(ctx, url); err == nil {
		c.Scheduled = int64(a.ApproximateDelayedCount)
		c.Active = int64(a.ApproximateMessageCount + a.ApproximateNotVisibleCount - a.ApproximateDelayedCount)
	}

	if a, err := m.GetQueueAttributes(ctx, dlqURL); err == nil {
		c.DeadLetter = int64(a.ApproximateMessageCount + a.ApproximateNotVisibleCount)
	}

	return c
}

// checkQueueTier enforces the queue properties a tier does not support: Basic
// has no sessions, duplicate detection or auto-forwarding, and only Premium
// takes maxMessageSizeInKilobytes. It also fills the tier's reported maximum
// message size.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-premium-messaging
func checkQueueTier(ns *namespaceState, s *driver.AzureQueueSettings) error {
	if ns.SKU.Name == tierBasic {
		for _, f := range []struct {
			prop string
			set  bool
		}{
			{propRequiresSession, s.RequiresSession},
			{propRequiresDupDetect, s.RequiresDuplicateDetection},
			{"ForwardTo", s.ForwardTo != ""},
			{"ForwardDeadLetteredMessagesTo", s.ForwardDeadLetteredTo != ""},
		} {
			if f.set {
				return tierError("The property '%s' cannot be set when creating a Queue because the namespace '%s' is using '%s' tier.",
					f.prop, ns.Name, tierBasic)
			}
		}
	}

	if err := resolveBasicTTL(ns, &s.DefaultMessageTimeToLive); err != nil {
		return err
	}

	kb, err := resolveMaxMessageSize(ns, s.MaxMessageSizeInKilobytes)
	if err != nil {
		return err
	}

	s.MaxMessageSizeInKilobytes = kb

	return nil
}

// resolveBasicTTL applies the Basic tier's message expiration, which is 14 days
// by default and at most. Other tiers have no limit.
// https://learn.microsoft.com/azure/service-bus-messaging/message-expiration
func resolveBasicTTL(ns *namespaceState, ttl *string) error {
	if ns.SKU.Name != tierBasic {
		return nil
	}

	if *ttl == "" {
		*ttl = basicMaxTTL
		return nil
	}

	if secs := ttlSecondsFromISO(*ttl); secs == 0 || secs > ttlSecondsFromISO(basicMaxTTL) {
		return badRequest("The value '%s' is not valid for defaultMessageTimeToLive: the maximum on the '%s' tier is 14 days.",
			*ttl, tierBasic)
	}

	return nil
}

// resolveMaxMessageSize returns the entity's maximum message size in KB: a
// Premium entity takes 1024 to 102400 (default 1024); Basic and Standard are
// fixed at 256 and reject any other value.
func resolveMaxMessageSize(ns *namespaceState, kb int64) (int64, error) {
	if ns.SKU.Name != tierPremium {
		if kb != 0 && kb != standardMaxMessageKB {
			return 0, tierError("The property 'MaxMessageSizeInKilobytes' is supported only on the Premium tier. Namespace '%s' is using '%s' tier.",
				ns.Name, ns.SKU.Name)
		}

		return standardMaxMessageKB, nil
	}

	if kb == 0 {
		return premiumMinMessageKB, nil
	}

	if kb < premiumMinMessageKB || kb > premiumMaxMessageKB {
		return 0, tierError("The value %d for 'MaxMessageSizeInKilobytes' is out of range. It must be between %d and %d.",
			kb, premiumMinMessageKB, premiumMaxMessageKB)
	}

	return kb, nil
}

// entityLimits are the settings queues, topics and subscriptions share. An
// empty string marks a setting the entity lacks or the caller omitted.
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

func checkQueueLimits(s *driver.AzureQueueSettings, existing *queueRecord) error {
	if err := checkEntityLimits(&entityLimits{
		status: &s.Status, lockDuration: s.LockDuration, autoDeleteOnIdle: s.AutoDeleteOnIdle,
		dupWindow: s.DuplicateDetectionHistoryTimeWindow, maxDeliveryCount: s.MaxDeliveryCount,
	}); err != nil || existing == nil {
		return err
	}

	if err := checkFixed("Queue", propRequiresSession, existing.Settings.RequiresSession, s.RequiresSession); err != nil {
		return err
	}

	return checkFixed("Queue", propRequiresDupDetect,
		existing.Settings.RequiresDuplicateDetection, s.RequiresDuplicateDetection)
}

// defaultLockDurationSeconds is the peek-lock visibility window a queue or
// subscription gets when its LockDuration property is absent, matching
// Service Bus' documented PT1M default.
const defaultLockDurationSeconds = 60

// lockDurationSeconds converts an ISO-8601 duration -- the subset Service
// Bus' LockDuration property uses, e.g. "PT30S", "PT1M", "PT1M30S" -- to
// whole seconds, defaulting to defaultLockDurationSeconds when s is empty or
// not in that shape.
func lockDurationSeconds(s string) int {
	rest, ok := strings.CutPrefix(s, "PT")
	if !ok {
		return defaultLockDurationSeconds
	}

	total := 0

	for _, unit := range [...]struct {
		suffix byte
		mult   int
	}{{'H', 3600}, {'M', 60}, {'S', 1}} {
		idx := strings.IndexByte(rest, unit.suffix)
		if idx < 0 {
			continue
		}

		n, err := strconv.Atoi(rest[:idx])
		if err != nil {
			return defaultLockDurationSeconds
		}

		total += n * unit.mult
		rest = rest[idx+1:]
	}

	if total <= 0 {
		return defaultLockDurationSeconds
	}

	return total
}

// dupDetectionWindow converts a duplicateDetectionHistoryTimeWindow ISO-8601
// duration to a Duration, falling back to Service Bus' 10-minute default for an
// empty or unparseable value.
func dupDetectionWindow(s string) time.Duration {
	if s == "" {
		return defaultDupDetectionWindow
	}

	secs := ttlSecondsFromISO(s)
	if secs <= 0 {
		return defaultDupDetectionWindow
	}

	return seconds(secs)
}

// secondsPerDay is the whole-seconds length of the ISO-8601 date component "D".
const secondsPerDay = 86400

// ttlSecondsFromISO converts a DefaultMessageTimeToLive ISO-8601 duration
// (e.g. "PT5S", "PT1M", "P1DT2H") to whole seconds, returning 0 for "no TTL":
// an empty value, the effectively-unlimited maxTimeToLive sentinel, or anything
// it cannot cleanly parse (fractional seconds, weeks/months/years). Only the
// day/hour/minute/second subset Service Bus emits is supported.
func ttlSecondsFromISO(s string) int {
	if s == "" || s == maxTimeToLive {
		return 0
	}

	rest, ok := strings.CutPrefix(s, "P")
	if !ok {
		return 0
	}

	datePart, timePart := rest, ""
	if i := strings.IndexByte(rest, 'T'); i >= 0 {
		datePart, timePart = rest[:i], rest[i+1:]
	}

	days, ok := scanDurationField(datePart, 'D')
	if !ok {
		return 0
	}

	secs, ok := scanTimeComponents(timePart)
	if !ok {
		return 0
	}

	total := min(min(days, maxDurationSeconds)*secondsPerDay+secs, maxDurationSeconds)
	if total <= 0 {
		return 0
	}

	return total
}

// scanTimeComponents sums the H/M/S components of an ISO-8601 duration's time
// part, reporting ok=false if any leftover text remains (an unsupported unit).
func scanTimeComponents(timePart string) (int, bool) {
	total := 0

	for _, unit := range [...]struct {
		suffix byte
		mult   int
	}{{'H', 3600}, {'M', 60}, {'S', 1}} {
		idx := strings.IndexByte(timePart, unit.suffix)
		if idx < 0 {
			continue
		}

		n, err := strconv.Atoi(timePart[:idx])
		if err != nil {
			return 0, false
		}

		total += min(n, maxDurationSeconds) * unit.mult
		timePart = timePart[idx+1:]
	}

	if timePart != "" {
		return 0, false
	}

	return total, true
}

// scanDurationField reads the integer preceding suffix in part, returning (0,
// true) when the suffix is absent and (0, false) when the number won't parse.
func scanDurationField(part string, suffix byte) (int, bool) {
	idx := strings.IndexByte(part, suffix)
	if idx < 0 {
		return 0, true
	}

	n, err := strconv.Atoi(part[:idx])
	if err != nil {
		return 0, false
	}

	return n, true
}
