package cloudwatchlogs

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatchlogs/dataprotection"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// logsSnapshot is the full serialized state of the CloudWatch Logs mock. The
// groups store holds an unexported *logGroup whose nested stores (streams, and
// the metric/subscription filter stores) must be captured, so it is promoted to
// an exported snapshot form keyed by group name. The wired deps (opts,
// monitoring, lambda, exportStore) are not serialized.
type logsSnapshot struct {
	Groups            map[string]*logGroupSnapshot `json:"groups,omitempty"`
	QueryResultKmsKey string                       `json:"queryResultKmsKey,omitempty"`
	FilterPeriods     map[string]filterPeriod      `json:"filterPeriods,omitempty"`
	Queries           memstore.Frozen              `json:"queries,omitzero"`
	ExportTasks       memstore.Frozen              `json:"exportTasks,omitzero"`
	AccountPolicies   []driver.AccountPolicy       `json:"accountPolicies,omitempty"`
}

// logGroupSnapshot mirrors logGroup. Its metric- and subscription-filter stores
// hold fully-exported driver pointer types, so they round-trip through the
// generic memstore helper; streams carries an exported form because logStream
// has an unexported mutex.
type logGroupSnapshot struct {
	Info          driver.LogGroupInfo           `json:"info"`
	KmsKeyID      string                        `json:"kmsKeyId,omitempty"`
	LogGroupClass string                        `json:"logGroupClass,omitempty"`
	Streams       map[string]*logStreamSnapshot `json:"streams,omitempty"`
	MetricFilters memstore.Frozen               `json:"metricFilters,omitzero"`
	SubFilters    memstore.Frozen               `json:"subFilters,omitzero"`
	// DataProtection is the group's data protection policy; events keep
	// their original text in driver.LogEvent.Unmasked.
	DataProtection *dataProtectionSnapshot `json:"dataProtection,omitempty"`
}

type dataProtectionSnapshot struct {
	Document        string    `json:"document"`
	LastUpdatedTime time.Time `json:"lastUpdatedTime"`
}

// logStreamSnapshot mirrors logStream, promoting its fields past the unexported
// mutex.
type logStreamSnapshot struct {
	Info    driver.LogStreamInfo `json:"info"`
	Events  []driver.LogEvent    `json:"events,omitempty"`
	Uploads uint64               `json:"uploads,omitempty"`
}

// Snapshot captures every log group's state as JSON. IncludeBodies is unused —
// log events are the payload and are always captured.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	snap := logsSnapshot{QueryResultKmsKey: m.queryResultKmsKey, FilterPeriods: maps.Clone(m.periods)}

	for _, ap := range m.accountPolicies {
		snap.AccountPolicies = append(snap.AccountPolicies, ap.info)
	}
	m.mu.RUnlock()

	snap.Queries = m.queries.Freeze()
	snap.ExportTasks = m.exports.Freeze()

	if m.groups.Len() == 0 {
		return snapshot.Value(snap), nil
	}

	snap.Groups = make(map[string]*logGroupSnapshot, m.groups.Len())

	for name, g := range m.groups.All() {
		snap.Groups[name] = snapshotGroup(g)
	}

	return snapshot.Value(snap), nil
}

func snapshotGroup(g *logGroup) *logGroupSnapshot {
	gs := &logGroupSnapshot{
		Info: g.info, KmsKeyID: g.kmsKeyID, LogGroupClass: g.class,
		MetricFilters: g.metricFilters.Freeze(), SubFilters: g.subFilters.Freeze(),
	}

	if gp := g.dataProtection; gp != nil {
		gs.DataProtection = &dataProtectionSnapshot{Document: gp.document, LastUpdatedTime: gp.updated}
	}

	if g.streams.Len() > 0 {
		gs.Streams = make(map[string]*logStreamSnapshot, g.streams.Len())

		for sName, s := range g.streams.All() {
			gs.Streams[sName] = &logStreamSnapshot{
				Info: s.info, Events: append([]driver.LogEvent(nil), s.events...), Uploads: s.uploads,
			}
		}
	}

	return gs
}

// Restore rebuilds every log group under its original name with its streams,
// events, and metric/subscription filters intact.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap logsSnapshot
	if err := json.Unmarshal(seg.State, &snap); err != nil {
		return fmt.Errorf("cloudwatchlogs: parse snapshot: %w", err)
	}

	// The open Live Tail sessions tail the state being replaced.
	m.sessions.Reset()

	m.mu.Lock()
	m.queryResultKmsKey = snap.QueryResultKmsKey

	m.periods = map[string]filterPeriod{}
	maps.Copy(m.periods, snap.FilterPeriods)
	m.mu.Unlock()

	if err := m.restoreAccountPolicies(snap.AccountPolicies); err != nil {
		return err
	}

	if err := m.queries.Thaw(snap.Queries); err != nil {
		return fmt.Errorf("cloudwatchlogs: restore queries: %w", err)
	}

	if err := m.exports.Thaw(snap.ExportTasks); err != nil {
		return fmt.Errorf("cloudwatchlogs: restore export tasks: %w", err)
	}

	for name, gs := range snap.Groups {
		g, err := restoreGroup(gs)
		if err != nil {
			return err
		}

		m.groups.Set(name, g)
	}

	return nil
}

func restoreGroup(gs *logGroupSnapshot) (*logGroup, error) {
	g := &logGroup{
		info:          gs.Info,
		kmsKeyID:      gs.KmsKeyID,
		class:         gs.LogGroupClass,
		streams:       memstore.New[*logStream](),
		metricFilters: memstore.New[*driver.MetricFilterInfo](),
		subFilters:    memstore.New[*driver.SubscriptionFilterInfo](),
	}

	if err := g.metricFilters.Thaw(gs.MetricFilters); err != nil {
		return nil, fmt.Errorf("cloudwatchlogs: restore metric filters: %w", err)
	}

	if err := g.subFilters.Thaw(gs.SubFilters); err != nil {
		return nil, fmt.Errorf("cloudwatchlogs: restore subscription filters: %w", err)
	}

	for sName, ss := range gs.Streams {
		g.streams.Set(sName, &logStream{info: ss.Info, events: ss.Events, uploads: ss.Uploads})
	}

	if dp := gs.DataProtection; dp != nil {
		p, err := dataprotection.ParseStored(dp.Document)
		if err != nil {
			return nil, fmt.Errorf("cloudwatchlogs: restore data protection policy: %w", err)
		}

		g.dataProtection = &groupPolicy{document: dp.Document, updated: dp.LastUpdatedTime, policy: p}
	}

	return g, nil
}

// restoreAccountPolicies rebuilds the account policies, re-parsing each
// document into the form ingest uses.
func (m *Mock) restoreAccountPolicies(infos []driver.AccountPolicy) error {
	policies := make(map[string]*accountPolicy, len(infos))

	for i := range infos {
		in := &driver.PutAccountPolicyInput{
			PolicyName: infos[i].PolicyName, PolicyType: infos[i].PolicyType, PolicyDocument: infos[i].PolicyDocument,
			Scope: infos[i].Scope, SelectionCriteria: infos[i].SelectionCriteria,
		}

		ap, err := m.buildAccountPolicy(in, false)
		if err != nil {
			return fmt.Errorf("cloudwatchlogs: restore account policy %s: %w", infos[i].PolicyName, err)
		}

		ap.info = infos[i]
		policies[accountPolicyKey(ap.info.PolicyType, ap.info.PolicyName)] = ap
	}

	m.mu.Lock()
	m.accountPolicies = policies
	m.mu.Unlock()

	return nil
}
