// Package logging provides an in-memory mock implementation of OCI Logging.
// It implements the portable logging driver: a log group is the log group, an
// OCI log is the log stream, and an ingested log entry is the log event.
//
// Real OCI splits the service across three API surfaces — the logging control
// plane for log groups and logs, loggingingestion for PutLogs and
// loggingsearch for SearchLogs. The mock holds all three behind one type; the
// wire handler keeps their paths apart.
package logging

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const timeFormat = time.RFC3339

// defaultRetentionDays is what a log group hands to logs created in it when
// the caller names no retention. Real OCI defaults a log to 30 days.
const defaultRetentionDays = 30

// defaultLogLimit caps a portable read that names no limit.
const defaultLogLimit = 100

// maxLogLimit is the largest limit a read may ask for. A caller-supplied limit
// sizes an allocation, so it is bounded rather than trusted.
const maxLogLimit = 10000

// OCI lifecycle states for log groups and logs.
const (
	StateCreating = "CREATING"
	StateActive   = "ACTIVE"
)

// Log types. A CUSTOM log takes entries from PutLogs; a SERVICE log is fed by
// an OCI service named in its configuration.
const (
	LogTypeCustom  = "CUSTOM"
	LogTypeService = "SERVICE"
)

// sourceTypeOCIService is the only source type OCI defines for a service log.
const sourceTypeOCIService = "OCISERVICE"

// OCID resource type segments.
const (
	typeLogGroup = "loggroup"
	typeLog      = "log"
)

// metricNamespace is the OCI Monitoring namespace Logging publishes under.
const metricNamespace = "oci_logging"

// compartmentIDName is OCI's name for a compartment, as a request parameter and
// as a metric dimension.
const compartmentIDName = "compartmentId"

// Compile-time check that Mock implements driver.Logging.
var _ driver.Logging = (*Mock)(nil)

// cloneGroup returns a copy of the group that shares no map with it.
func cloneGroup(g *driver.OCILogGroup) driver.OCILogGroup {
	out := *g
	out.FreeformTags = copyTags(g.FreeformTags)

	return out
}

// cloneLog returns a copy of the log that shares no pointer or map with it, so a
// value handed to a caller is not written by a later mutation of the store.
func cloneLog(l *driver.OCILog) driver.OCILog {
	out := *l
	out.FreeformTags = copyTags(l.FreeformTags)

	if l.Configuration != nil {
		cfg := *l.Configuration
		cfg.Source.Parameters = copyTags(l.Configuration.Source.Parameters)
		out.Configuration = &cfg
	}

	return out
}

// logRecord is a log and the entries ingested into it. Its fields are exported
// so the record round-trips through the generic memstore snapshot helper, which
// serializes as JSON.
type logRecord struct {
	Log     driver.OCILog
	Entries []driver.OCILogEntry
}

// Mock is an in-memory mock implementation of the OCI Logging service.
type Mock struct {
	// mu guards every store and the values they hold. Operations span more
	// than one store — deleting a group walks the logs, search walks groups
	// and logs together — so one lock covers them rather than each store's own.
	mu sync.RWMutex

	groups *memstore.Store[*driver.OCILogGroup]
	logs   *memstore.Store[*logRecord]
	opts   *config.Options

	monitoring mondriver.Monitoring
}

// New creates a new OCI Logging mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		groups: memstore.New[*driver.OCILogGroup](),
		logs:   memstore.New[*logRecord](),
		opts:   opts,
	}
}

// SetMonitoring points the mock at the monitoring service so ingestion
// publishes OCI Logging's metrics.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.monitoring = mon
}

// newOCID mints an OCID for the given resource type in the configured realm
// and region.
func (m *Mock) newOCID(resourceType string) string {
	return idgen.OCID(resourceType, m.opts.Realm, m.opts.OCIRegion())
}

// now returns the current time in OCI's timestamp format.
func (m *Mock) now() string {
	return m.opts.Clock.Now().UTC().Format(timeFormat)
}

// compartmentOr falls back to the configured default compartment, which is
// where a resource lands when the caller names none.
func (m *Mock) compartmentOr(id string) string {
	if id != "" {
		return id
	}

	return m.opts.CompartmentID
}

// groupByName resolves a log group by display name within one compartment.
// Display names are unique per compartment, as in real OCI. The caller holds mu.
func (m *Mock) groupByName(compartmentID, name string) (*driver.OCILogGroup, bool) {
	for _, g := range m.groups.SortedValues() {
		if g.CompartmentID == compartmentID && g.DisplayName == name {
			return g, true
		}
	}

	return nil, false
}

// portableGroupByName resolves a log group by display name alone, the only
// handle the portable driver has. A name held in more than one compartment is
// ambiguous, so it is rejected rather than resolved arbitrarily. The caller
// holds mu.
func (m *Mock) portableGroupByName(name string) (*driver.OCILogGroup, error) {
	var found *driver.OCILogGroup

	for _, g := range m.groups.SortedValues() {
		if g.DisplayName != name {
			continue
		}

		if found != nil {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"log group %q exists in more than one compartment (%s, %s); "+
					"address it through the OCI API by OCID",
				name, found.CompartmentID, g.CompartmentID)
		}

		found = g
	}

	if found == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "log group %q not found", name)
	}

	return found, nil
}

// logByName resolves a log by display name within a group. The caller holds mu.
func (m *Mock) logByName(groupID, name string) (*logRecord, bool) {
	for _, rec := range m.logs.SortedValues() {
		if rec.Log.LogGroupID == groupID && rec.Log.DisplayName == name {
			return rec, true
		}
	}

	return nil, false
}

// logsIn returns every log belonging to a group, ordered by OCID. The caller
// holds mu.
func (m *Mock) logsIn(groupID string) []*logRecord {
	var out []*logRecord

	for _, rec := range m.logs.SortedValues() {
		if rec.Log.LogGroupID == groupID {
			out = append(out, rec)
		}
	}

	return out
}

// storedBytes sums the entry payloads held under a group. The caller holds mu.
func (m *Mock) storedBytes(groupID string) int64 {
	var total int64

	for _, rec := range m.logsIn(groupID) {
		for i := range rec.Entries {
			total += int64(len(rec.Entries[i].Data))
		}
	}

	return total
}

// ingestionDims are the dimensions OCI Logging's ingestion metrics carry.
func ingestionDims(compartmentID, groupID, logID string) map[string]string {
	return map[string]string{"logId": logID, "logGroupId": groupID, compartmentIDName: compartmentID}
}

// emitMetric publishes one Logging metric. Called with mu released, so a
// monitoring driver reaching back into this mock cannot deadlock.
func (m *Mock) emitMetric(
	ctx context.Context, mon mondriver.Monitoring, name string, value float64, dims map[string]string,
) {
	if mon == nil {
		return
	}

	// Publication is best-effort: a metric the monitoring mock refuses must
	// not fail the ingestion that produced it.
	_ = mon.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace:  metricNamespace,
		MetricName: name,
		Value:      value,
		Unit:       "Count",
		Dimensions: dims,
		Timestamp:  m.opts.Clock.Now(),
	}})
}

// copyTags returns a copy of a tag map, or nil for an empty one.
func copyTags(tags map[string]string) map[string]string {
	if len(tags) == 0 {
		return nil
	}

	return maps.Clone(tags)
}

// requireName rejects an empty resource name, which OCI does not accept.
func requireName(name, what string) error {
	if name == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s is required", what)
	}

	return nil
}
