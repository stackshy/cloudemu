package monitoring

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/monitoring/alarmeval"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// OCIAlarmSpec describes an OCI alarm, whose condition is a single query string
// rather than the portable metric/threshold pair.
type OCIAlarmSpec struct {
	DisplayName                string
	CompartmentID              string
	MetricCompartmentID        string
	Namespace                  string
	ResourceGroup              string
	Query                      string
	Resolution                 string
	PendingDuration            string
	Severity                   string
	Body                       string
	MessageFormat              string
	RepeatNotificationDuration string
	Destinations               []string
	FreeformTags               map[string]string
	DefinedTags                map[string]map[string]any //clonegen:tree
	IsEnabled                  bool
}

// OCIAlarm is a stored alarm with its generated identity and current status.
type OCIAlarm struct {
	ID             string
	Spec           OCIAlarmSpec
	Status         string // "FIRING", "OK" or "SUSPENDED"
	LifecycleState string
	TimeCreated    time.Time
	TimeUpdated    time.Time
	TimeTriggered  time.Time
}

// CreateOCIAlarm creates a compartment-scoped alarm and returns it.
//
//nolint:gocritic // hugeParam: spec is the alarm's full definition.
func (m *Mock) CreateOCIAlarm(_ context.Context, spec OCIAlarmSpec) (*OCIAlarm, error) {
	if err := validateSpec(&spec); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()
	rec := &alarmRecord{
		id:             idgen.OCID("alarm", m.opts.Realm, m.opts.OCIRegion()),
		place:          scope.Scope{Compartment: spec.CompartmentID},
		spec:           spec.Clone(),
		status:         StatusOK,
		lifecycleState: lifecycleActive,
		timeCreated:    now,
		timeUpdated:    now,
	}

	if err := m.insertAlarm(rec); err != nil {
		return nil, err
	}

	return m.evaluated(rec).info(), nil
}

// insertAlarm stores an alarm unless its compartment already holds its display
// name. Real OCI allows duplicate display names; the portable driver addresses
// alarms by name, so this mock requires them unique per compartment. The scan
// and the insert share one lock, so two concurrent creates cannot both win.
func (m *Mock) insertAlarm(rec *alarmRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkNameFree(rec, rec.spec.DisplayName); err != nil {
		return err
	}

	m.alarms.Set(rec.id, rec)

	return nil
}

// checkNameFree reports a display name an alarm other than rec already holds in
// rec's compartment. The caller holds m.mu until it has stored the name.
func (m *Mock) checkNameFree(rec *alarmRecord, name string) error {
	for _, other := range m.alarms.SortedValues() {
		if other.id == rec.id || other.place.Compartment != rec.place.Compartment {
			continue
		}

		if other.spec.DisplayName == name {
			return cerrors.Newf(cerrors.AlreadyExists, "alarm %q already exists in compartment %s",
				name, rec.place.Compartment)
		}
	}

	return nil
}

// GetOCIAlarm returns the alarm with the given OCID.
func (m *Mock) GetOCIAlarm(_ context.Context, id string) (*OCIAlarm, error) {
	rec, ok := m.alarms.Get(id)
	if !ok {
		return nil, alarmNotFound(id)
	}

	return rec.info(), nil
}

// ListOCIAlarms returns the alarms in a compartment, ordered by OCID.
func (m *Mock) ListOCIAlarms(_ context.Context, compartmentID string) ([]*OCIAlarm, error) {
	if compartmentID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "compartmentId is required")
	}

	want := scope.Scope{Compartment: compartmentID}
	out := make([]*OCIAlarm, 0)

	for _, rec := range m.alarms.SortedValues() {
		if !rec.place.Matches(want) {
			continue
		}

		out = append(out, rec.info())
	}

	return out, nil
}

// UpdateOCIAlarm replaces an alarm's definition. The compartment is fixed at
// create time, as it is in real OCI.
//
//nolint:gocritic // hugeParam: spec is the alarm's full definition.
func (m *Mock) UpdateOCIAlarm(_ context.Context, id string, spec OCIAlarmSpec) (*OCIAlarm, error) {
	rec, ok := m.alarms.Get(id)
	if !ok {
		return nil, alarmNotFound(id)
	}

	spec.CompartmentID = rec.spec.CompartmentID
	if err := validateSpec(&spec); err != nil {
		return nil, err
	}

	updated, err := m.applySpec(rec, &spec)
	if err != nil {
		return nil, err
	}

	return m.evaluated(updated).info(), nil
}

// applySpec replaces an alarm's definition under one lock, refusing a display
// name another alarm in the compartment holds. That is the rule create
// enforces, so an update cannot make the duplicate create refuses.
func (m *Mock) applySpec(rec *alarmRecord, spec *OCIAlarmSpec) (*alarmRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkNameFree(rec, spec.DisplayName); err != nil {
		return nil, err
	}

	var updated *alarmRecord

	if !m.alarms.Update(rec.id, func(next *alarmRecord) *alarmRecord {
		next.spec = spec.Clone()
		next.timeUpdated = m.opts.Clock.Now().UTC()
		next.breachSince = time.Time{} // A new condition starts a new pending window.
		updated = next

		return next
	}) {
		return nil, alarmNotFound(rec.id)
	}

	return updated, nil
}

// alarmNotFound reports an alarm OCID that names nothing.
func alarmNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "alarm %q not found", id)
}

// DeleteOCIAlarm deletes the alarm with the given OCID.
func (m *Mock) DeleteOCIAlarm(_ context.Context, id string) error {
	if !m.alarms.Delete(id) {
		return alarmNotFound(id)
	}

	return nil
}

// OCIAlarmHistory returns an alarm's state transitions, most recent last.
func (m *Mock) OCIAlarmHistory(_ context.Context, id string, limit int) ([]driver.AlarmHistoryEntry, error) {
	rec, ok := m.alarms.Get(id)
	if !ok {
		return nil, alarmNotFound(id)
	}

	entries := append([]driver.AlarmHistoryEntry(nil), rec.history...)
	if limit > 0 && len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}

	return entries, nil
}

// Tick evaluates every alarm at now and applies the metric retention, also to
// series nothing reads. Real OCI evaluates an alarm once a minute, so its
// pending duration passes without new data. It reports whether any of that
// changed state.
func (m *Mock) Tick(_ context.Context, now time.Time) bool {
	now = now.UTC()
	changed := false

	for id := range m.alarms.All() {
		if m.evaluate(id, now) {
			changed = true
		}
	}

	return m.metrics.Compact(now) || changed
}

// TickPhase runs the alarms after the services that publish metrics in the same tick.
func (*Mock) TickPhase() int { return config.TickPhaseMonitor }

// evaluateAlarms re-evaluates every alarm watching metrics in a compartment.
func (m *Mock) evaluateAlarms(compartmentID string, now time.Time) {
	for id, rec := range m.alarms.All() {
		if rec.spec.MetricCompartmentID == compartmentID {
			m.evaluate(id, now)
		}
	}
}

// evaluated re-evaluates one alarm and returns it as it is afterwards.
func (m *Mock) evaluated(rec *alarmRecord) *alarmRecord {
	m.evaluate(rec.id, m.opts.Clock.Now().UTC())

	if cur, ok := m.alarms.Get(rec.id); ok {
		return cur
	}

	return rec
}

// evaluate compares an alarm's query against the data in its window at now and
// records any status change. An alarm without data keeps its status. It reports
// whether the alarm changed.
func (m *Mock) evaluate(id string, now time.Time) bool {
	m.evalMu.Lock()
	defer m.evalMu.Unlock()

	rec, ok := m.alarms.Get(id)
	if !ok {
		return false
	}

	if !rec.spec.IsEnabled {
		return m.transition(id, StatusSuspended, "Alarm is disabled", now)
	}

	matched, known := m.queryMatches(&rec.spec, now)

	switch {
	case !known:
		return false
	case !matched:
		cleared := m.clearBreach(id)

		return m.transition(id, StatusOK, "Alarm query did not match", now) || cleared
	case m.breaching(id, now, pendingOf(rec.spec.PendingDuration)):
		return m.transition(id, StatusFiring, "Alarm query matched", now) || rec.breachSince.IsZero()
	default:
		return rec.breachSince.IsZero()
	}
}

// queryMatches reports whether an alarm's condition holds at now. known is false
// when its window has no data. The window ends with now and starts on a whole
// minute, as the stored data does.
func (m *Mock) queryMatches(spec *OCIAlarmSpec, now time.Time) (matched, known bool) {
	cond, err := parseQuery(spec.Query)
	if err != nil {
		return false, false
	}

	interval := max(cond.interval, minResolution)
	filter := OCIMetricFilter{
		Namespace:     spec.Namespace,
		ResourceGroup: spec.ResourceGroup,
		Name:          cond.metricName,
	}

	var data []driver.MetricDatum

	for _, s := range m.selectSeries(spec.MetricCompartmentID, filter, cond.dimensions) {
		// The end of a read is exclusive.
		data = append(data, m.metrics.Query(s.key, now.Add(-interval).Truncate(minResolution), now.Add(1), interval)...)
	}

	value, known := alarmeval.StatValue(data, cond.stat)

	return known && compare(value, cond.threshold, cond.operator), known
}

// breaching records when a breach was first seen and reports whether it has
// since persisted for the alarm's pending duration, which real OCI requires
// before an alarm fires.
func (m *Mock) breaching(id string, now time.Time, pending time.Duration) bool {
	fires := false

	m.alarms.Update(id, func(rec *alarmRecord) *alarmRecord {
		if rec.breachSince.IsZero() {
			rec.breachSince = now
		}

		fires = now.Sub(rec.breachSince) >= pending

		return rec
	})

	return fires
}

// clearBreach forgets a breach the alarm has recovered from. It reports whether
// there was one.
func (m *Mock) clearBreach(id string) bool {
	if rec, ok := m.alarms.Get(id); !ok || rec.breachSince.IsZero() {
		return false
	}

	return m.alarms.Update(id, func(edit *alarmRecord) *alarmRecord {
		edit.breachSince = time.Time{}

		return edit
	})
}

// transition records a status change at now and its history entry. It reports
// whether the status changed.
func (m *Mock) transition(id, status, reason string, now time.Time) bool {
	if rec, ok := m.alarms.Get(id); !ok || rec.status == status {
		return false
	}

	changed := false

	m.alarms.Update(id, func(edit *alarmRecord) *alarmRecord {
		if edit.status != status {
			edit.moveTo(status, reason, now)

			changed = true
		}

		return edit
	})

	return changed
}

// moveTo changes an alarm's status at now and adds the history entry.
func (rec *alarmRecord) moveTo(status, reason string, now time.Time) {
	rec.history = append(rec.history, driver.AlarmHistoryEntry{
		AlarmName: rec.spec.DisplayName,
		Timestamp: now,
		OldState:  rec.status,
		NewState:  status,
		Reason:    reason,
	})

	rec.status = status
	rec.timeUpdated = now

	if status == StatusFiring {
		rec.timeTriggered = now
	}
}

// lookupByName returns the alarm with a display name in a compartment.
func (m *Mock) lookupByName(compartmentID, name string) *alarmRecord {
	for _, rec := range m.alarms.SortedValues() {
		if rec.place.Compartment == compartmentID && rec.spec.DisplayName == name {
			return rec
		}
	}

	return nil
}

// info copies a stored alarm for a caller.
func (rec *alarmRecord) info() *OCIAlarm {
	return &OCIAlarm{
		ID:             rec.id,
		Spec:           rec.spec.Clone(),
		Status:         rec.status,
		LifecycleState: rec.lifecycleState,
		TimeCreated:    rec.timeCreated,
		TimeUpdated:    rec.timeUpdated,
		TimeTriggered:  rec.timeTriggered,
	}
}

// validateSpec rejects an alarm OCI would reject and fills its defaults.
func validateSpec(spec *OCIAlarmSpec) error {
	switch {
	case spec.DisplayName == "":
		return cerrors.New(cerrors.InvalidArgument, "displayName is required")
	case spec.CompartmentID == "":
		return cerrors.New(cerrors.InvalidArgument, "compartmentId is required")
	case spec.Query == "":
		return cerrors.New(cerrors.InvalidArgument, "query is required")
	}

	// The query is parsed here rather than only at evaluation time: one evaluate
	// cannot read would otherwise be stored ACTIVE and never fire.
	if _, err := parseQuery(spec.Query); err != nil {
		return err
	}

	applyDefaults(spec)

	return validateFields(spec)
}

// applyDefaults fills the alarm fields OCI supplies when a caller omits them.
func applyDefaults(spec *OCIAlarmSpec) {
	if spec.MetricCompartmentID == "" {
		spec.MetricCompartmentID = spec.CompartmentID
	}

	if spec.Resolution == "" {
		spec.Resolution = defaultResolution
	}

	if spec.Severity == "" {
		spec.Severity = severityWarning
	}

	if spec.Destinations == nil {
		spec.Destinations = []string{}
	}
}

// validateFields checks the alarm values OCI constrains to an enum or a format.
func validateFields(spec *OCIAlarmSpec) error {
	if !slices.Contains(severities(), spec.Severity) {
		return cerrors.Newf(cerrors.InvalidArgument, "severity %q must be one of %s",
			spec.Severity, strings.Join(severities(), ", "))
	}

	if _, ok := parsePending(spec.PendingDuration); !ok {
		return cerrors.Newf(cerrors.InvalidArgument,
			"pendingDuration %q is not an ISO-8601 duration such as PT5M", spec.PendingDuration)
	}

	if step, err := time.ParseDuration(spec.Resolution); err != nil || step < minResolution {
		return cerrors.Newf(cerrors.InvalidArgument, "resolution %q must be an interval of at least %s",
			spec.Resolution, resolutionLabel(minResolution))
	}

	return nil
}

// severities lists the alarm severities OCI accepts, most severe first.
func severities() []string {
	return []string{severityCritical, severityError, severityWarning, severityInfo}
}

// alarmDuration parses an alarm interval, falling back to the default period.
func alarmDuration(raw string) time.Duration {
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}

	return defaultPeriod * time.Second
}

// pendingOf reads OCI's pendingDuration, an ISO-8601 duration such as PT5M. An
// absent one fires on the first breach, so a program that uses the Go API without
// ticks sees its alarm fire on the datapoint that breaches it.
// An unreadable one never reaches here; validateFields rejects it at create.
func pendingOf(raw string) time.Duration {
	pending, _ := parsePending(raw)

	return pending
}

// parsePending parses an ISO-8601 duration, reporting whether it is one. An
// empty duration is no duration, which the field permits.
func parsePending(raw string) (pending time.Duration, ok bool) {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if trimmed == "" {
		return 0, true
	}

	body, found := strings.CutPrefix(trimmed, "P")
	if !found || !strings.ContainsAny(body, "0123456789") {
		return 0, false
	}

	date, clock, _ := strings.Cut(body, "T")

	days, ok := isoParts(date, map[byte]time.Duration{'D': 24 * time.Hour})
	if !ok {
		return 0, false
	}

	rest, ok := isoParts(clock, map[byte]time.Duration{'H': time.Hour, 'M': time.Minute, 'S': time.Second})
	if !ok {
		return 0, false
	}

	return days + rest, true
}

// isoParts sums the <number><unit> pairs of one half of an ISO-8601 duration.
func isoParts(s string, units map[byte]time.Duration) (total time.Duration, ok bool) {
	digits := 0

	for i := range len(s) {
		if s[i] >= '0' && s[i] <= '9' {
			digits++
			continue
		}

		unit, known := units[s[i]]
		if !known || digits == 0 {
			return 0, false
		}

		n, err := strconv.Atoi(s[i-digits : i])
		if err != nil {
			return 0, false
		}

		total += time.Duration(n) * unit
		digits = 0
	}

	return total, digits == 0
}
