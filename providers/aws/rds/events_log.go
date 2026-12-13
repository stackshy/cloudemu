package rds

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	// maxEventLog bounds the in-memory event timeline; the oldest event is
	// dropped first once it is full.
	maxEventLog = 1000
	// eventRetention is how far back DescribeEvents can see ("the past 14 days").
	eventRetention = 14 * 24 * time.Hour
	// defaultEventWindowMinutes is the DescribeEvents window when no
	// Duration/StartTime is given ("past hour").
	defaultEventWindowMinutes = 60
	// maxEventDurationMinutes is the largest accepted Duration (14 days).
	maxEventDurationMinutes = 20160

	defaultEventMaxRecords = 100
	minEventMaxRecords     = 20
	maxEventMaxRecords     = 100

	eventMarkerPrefix = "rdsev:"

	catCreation     = "creation"
	catDeletion     = "deletion"
	catNotification = "notification"
	catAvailability = "availability"
	catBackup       = "backup"
	catConfigChange = "configuration change"
	catRestoration  = "restoration"
	catFailover     = "failover"

	sourceTypeInstance        = "db-instance"
	sourceTypeCluster         = "db-cluster"
	sourceTypeSnapshot        = "db-snapshot"
	sourceTypeClusterSnapshot = "db-cluster-snapshot"
	sourceTypeParameterGroup  = "db-parameter-group"
)

// RDS event IDs the emulator records. Every ID, category and message below is
// taken from the "Amazon RDS event categories and event messages" page:
// https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/USER_Events.Messages.html
const (
	evInstanceCreated        = "RDS-EVENT-0005"
	evInstanceDeleted        = "RDS-EVENT-0003"
	evInstanceStarted        = "RDS-EVENT-0088"
	evInstanceStopped        = "RDS-EVENT-0087"
	evInstanceRestarted      = "RDS-EVENT-0006"
	evBackupStarted          = "RDS-EVENT-0001"
	evBackupFinished         = "RDS-EVENT-0002"
	evParamGroupApplied      = "RDS-EVENT-0011"
	evClassModifying         = "RDS-EVENT-0012"
	evClassModified          = "RDS-EVENT-0014"
	evStorageModifying       = "RDS-EVENT-0018"
	evStorageModified        = "RDS-EVENT-0017"
	evMultiAZModifying       = "RDS-EVENT-0024"
	evMultiAZModified        = "RDS-EVENT-0025"
	evSingleAZModifying      = "RDS-EVENT-0030"
	evSingleAZModified       = "RDS-EVENT-0029"
	evBackupsDisabled        = "RDS-EVENT-0028"
	evBackupsEnabled         = "RDS-EVENT-0032"
	evMasterReset            = "RDS-EVENT-0016"
	evRestoredFromInstance   = "RDS-EVENT-0019"
	evRestoredFromSnapshot   = "RDS-EVENT-0043"
	evSnapshotCreating       = "RDS-EVENT-0040"
	evSnapshotCreated        = "RDS-EVENT-0042"
	evSnapshotDeleted        = "RDS-EVENT-0041"
	evClusterSnapshotCreate  = "RDS-EVENT-0074"
	evClusterSnapshotCreated = "RDS-EVENT-0075"
	evClusterCreated         = "RDS-EVENT-0170"
	evClusterFailover        = "RDS-EVENT-0071"
	evParameterUpdated       = "RDS-EVENT-0037"
)

// eventDef is one documented event: its source type, category and message
// template.
type eventDef struct {
	sourceType string
	category   string
	format     string
}

// eventDefs is the pinned event ID -> definition table (see the URL above).
//
//nolint:gochecknoglobals // static lookup table
var eventDefs = map[string]eventDef{
	evInstanceCreated:   {sourceTypeInstance, catCreation, "DB instance created."},
	evInstanceDeleted:   {sourceTypeInstance, catDeletion, "DB instance deleted."},
	evInstanceStarted:   {sourceTypeInstance, catNotification, "DB instance started."},
	evInstanceStopped:   {sourceTypeInstance, catNotification, "DB instance stopped."},
	evInstanceRestarted: {sourceTypeInstance, catAvailability, "DB instance restarted."},
	evBackupStarted:     {sourceTypeInstance, catBackup, "Backing up DB instance."},
	evBackupFinished:    {sourceTypeInstance, catBackup, "Finished DB instance backup."},
	evParamGroupApplied: {sourceTypeInstance, catConfigChange, "Updated to use DBParameterGroup %s."},
	evClassModifying:    {sourceTypeInstance, catConfigChange, "Applying modification to database instance class."},
	evClassModified:     {sourceTypeInstance, catConfigChange, "Finished applying modification to DB instance class."},
	evStorageModifying:  {sourceTypeInstance, catConfigChange, "Applying modification to allocated storage."},
	evStorageModified:   {sourceTypeInstance, catConfigChange, "Finished applying modification to allocated storage."},
	evMultiAZModifying:  {sourceTypeInstance, catConfigChange, "Applying modification to convert to a Multi-AZ DB instance."},
	evMultiAZModified:   {sourceTypeInstance, catConfigChange, "Finished applying modification to convert to a Multi-AZ DB instance."},
	evSingleAZModifying: {
		sourceTypeInstance, catConfigChange,
		"Applying modification to convert to a standard (Single-AZ) DB instance.",
	},
	evSingleAZModified: {
		sourceTypeInstance, catConfigChange,
		"Finished applying modification to convert to a standard (Single-AZ) DB instance.",
	},
	evBackupsDisabled:        {sourceTypeInstance, catConfigChange, "Disabled automated backups."},
	evBackupsEnabled:         {sourceTypeInstance, catConfigChange, "Enabled automated backups."},
	evMasterReset:            {sourceTypeInstance, catConfigChange, "Reset master credentials."},
	evRestoredFromInstance:   {sourceTypeInstance, catRestoration, "Restored from DB instance %s to %s."},
	evRestoredFromSnapshot:   {sourceTypeInstance, catRestoration, "Restored from snapshot %s."},
	evSnapshotCreating:       {sourceTypeSnapshot, catCreation, "Creating manual snapshot."},
	evSnapshotCreated:        {sourceTypeSnapshot, catCreation, "Manual snapshot created."},
	evSnapshotDeleted:        {sourceTypeSnapshot, catDeletion, "Deleted user snapshot."},
	evClusterSnapshotCreate:  {sourceTypeClusterSnapshot, catBackup, "Creating manual cluster snapshot."},
	evClusterSnapshotCreated: {sourceTypeClusterSnapshot, catBackup, "Manual cluster snapshot created."},
	evClusterCreated:         {sourceTypeCluster, catCreation, "DB cluster created."},
	evClusterFailover:        {sourceTypeCluster, catFailover, "Completed failover to DB instance: %s."},
	evParameterUpdated:       {sourceTypeParameterGroup, catConfigChange, "Updated parameter %s to %s with apply method %s."},
}

// eventRecord is a stored event plus its RDS event ID (not part of the
// DescribeEvents Event shape, but carried in subscription notifications).
type eventRecord struct {
	rdsdriver.Event
	EventID string `json:"eventId"`
}

// pendingDelivery is a notification to publish once the caller has released the
// provider lock.
type pendingDelivery struct {
	topicARN string
	message  string
}

// SNSPublisher publishes a message to an SNS topic by ARN. It is satisfied by
// the SNS backend's PublishExternal.
type SNSPublisher interface {
	PublishExternal(ctx context.Context, topicARN, message string) error
}

// eventState is the event timeline plus the notifications waiting to be
// delivered. It has its own lock so recording an event never needs the provider
// lock beyond the caller's.
type eventState struct {
	mu      sync.Mutex
	log     []eventRecord
	pending []pendingDelivery
	sns     SNSPublisher
}

// SetSNSPublisher wires the SNS backend that receives event-subscription
// notifications. Nil (the default) records events but delivers nothing.
func (m *Mock) SetSNSPublisher(p SNSPublisher) {
	m.events.mu.Lock()
	defer m.events.mu.Unlock()

	m.events.sns = p
}

// recordEvent appends the documented event id for the source to the timeline and
// queues a notification for every matching enabled subscription. It never
// publishes: callers publish with flushEvents after releasing m.mu. args fill the
// message template.
func (m *Mock) recordEvent(ctx context.Context, id, sourceID, sourceARN string, args ...any) {
	def, ok := eventDefs[id]
	if !ok {
		return
	}

	ev := eventRecord{
		Event: rdsdriver.Event{
			SourceIdentifier: sourceID,
			SourceType:       def.sourceType,
			SourceARN:        sourceARN,
			Message:          fmt.Sprintf(def.format, args...),
			EventCategories:  []string{def.category},
			Date:             m.opts.Clock.Now().UTC(),
		},
		EventID: id,
	}

	subs := m.eventSubs.SortedValues()
	region := regionctx.RegionOr(ctx, m.opts.Region)

	m.events.mu.Lock()
	defer m.events.mu.Unlock()

	m.events.log = append(m.events.log, ev)
	if over := len(m.events.log) - maxEventLog; over > 0 {
		m.events.log = append([]eventRecord(nil), m.events.log[over:]...)
	}

	for i := range subs {
		if subscriptionMatches(&subs[i], &ev) {
			m.events.pending = append(m.events.pending,
				pendingDelivery{topicARN: subs[i].SnsTopicARN, message: notificationBody(&ev, region)})
		}
	}
}

// flushEvents publishes the queued notifications. It must be called with no
// provider lock held (SNS fan-out takes its own locks and may call back).
func (m *Mock) flushEvents(ctx context.Context) {
	m.events.mu.Lock()
	pending := m.events.pending
	m.events.pending = nil
	pub := m.events.sns
	m.events.mu.Unlock()

	if pub == nil {
		return
	}

	for _, p := range pending {
		_ = pub.PublishExternal(ctx, p.topicARN, p.message)
	}
}

// subscriptionMatches reports whether an event should be delivered through sub:
// the subscription is enabled and its source type, source ids and event
// categories (each empty = match all) all accept the event.
func subscriptionMatches(sub *rdsdriver.EventSubscription, ev *eventRecord) bool {
	if !sub.Enabled || sub.SnsTopicARN == "" {
		return false
	}

	if sub.SourceType != "" && sub.SourceType != ev.SourceType {
		return false
	}

	if len(sub.SourceIDs) > 0 && indexOf(sub.SourceIDs, ev.SourceIdentifier) < 0 {
		return false
	}

	return len(sub.EventCategories) == 0 || anyIn(sub.EventCategories, ev.EventCategories)
}

func anyIn(want, have []string) bool {
	for _, w := range want {
		if indexOf(have, w) >= 0 {
			return true
		}
	}

	return false
}

// notificationBody renders the SNS message for an event. APPROXIMATE: the RDS
// documentation does not specify the SNS body (only the EventBridge JSON), so
// this follows the legacy RDS notification layout from observation.
func notificationBody(ev *eventRecord, region string) string {
	b, _ := json.Marshal(struct {
		EventSource    string `json:"Event Source"`
		EventTime      string `json:"Event Time"`
		IdentifierLink string `json:"Identifier Link"`
		SourceID       string `json:"Source ID"`
		SourceARN      string `json:"Source ARN"`
		EventID        string `json:"Event ID"`
		EventMessage   string `json:"Event Message"`
	}{
		EventSource:    ev.SourceType,
		EventTime:      ev.Date.Format("2006-01-02 15:04:05.000"),
		IdentifierLink: identifierLink(ev, region),
		SourceID:       ev.SourceIdentifier,
		SourceARN:      ev.SourceARN,
		EventID:        ev.EventID,
		EventMessage:   ev.Message,
	})

	return string(b)
}

func identifierLink(ev *eventRecord, region string) string {
	anchor := map[string]string{
		sourceTypeInstance:        "dbinstance:id=",
		sourceTypeCluster:         "dbclusters:id=",
		sourceTypeSnapshot:        "db-snapshot:id=",
		sourceTypeClusterSnapshot: "db-cluster-snapshot:id=",
		sourceTypeParameterGroup:  "parameter-groups-detail:ids=",
	}[ev.SourceType]

	return "https://console.aws.amazon.com/rds/home?region=" + region + "#" + anchor + ev.SourceIdentifier
}

// DescribeEvents returns the events matching the filters, oldest first. The
// window defaults to the past 60 minutes; an explicit StartTime overrides
// Duration, and nothing older than 14 days is returned.
//
//nolint:gocritic // in matches the driver interface signature.
func (m *Mock) DescribeEvents(_ context.Context, in rdsdriver.DescribeEventsInput) ([]rdsdriver.Event, string, error) {
	start, end, limit, offset, err := m.resolveEventQuery(&in)
	if err != nil {
		return nil, "", err
	}

	m.events.mu.Lock()
	matched := make([]rdsdriver.Event, 0)

	for i := range m.events.log {
		ev := &m.events.log[i].Event
		if eventMatches(ev, &in, start, end) {
			matched = append(matched, cloneEvent(ev))
		}
	}
	m.events.mu.Unlock()

	if offset > len(matched) {
		offset = len(matched)
	}

	matched = matched[offset:]
	if len(matched) <= limit {
		return matched, "", nil
	}

	return matched[:limit], encodeEventMarker(offset + limit), nil
}

func (m *Mock) resolveEventQuery(in *rdsdriver.DescribeEventsInput) (start, end time.Time, limit, offset int, err error) {
	if verr := validateEventQuery(in); verr != nil {
		return start, end, 0, 0, verr
	}

	limit = in.MaxRecords
	if limit == 0 {
		limit = defaultEventMaxRecords
	}

	offset, err = decodeEventMarker(in.Marker)
	if err != nil {
		return start, end, 0, 0, err
	}

	now := m.opts.Clock.Now().UTC()

	end = in.EndTime
	if end.IsZero() {
		end = now
	}

	start = in.StartTime
	if start.IsZero() {
		minutes := in.Duration
		if minutes == 0 {
			minutes = defaultEventWindowMinutes
		}

		start = end.Add(-time.Duration(minutes) * time.Minute)
	}

	if floor := now.Add(-eventRetention); start.Before(floor) {
		start = floor
	}

	return start, end, limit, offset, nil
}

// validateEventQuery applies the documented DescribeEvents constraints.
func validateEventQuery(in *rdsdriver.DescribeEventsInput) error {
	if in.SourceIdentifier != "" && in.SourceType == "" {
		return rdsdriver.NewParameterCombinationError("SourceType must be supplied when SourceIdentifier is supplied.")
	}

	if in.MaxRecords != 0 && (in.MaxRecords < minEventMaxRecords || in.MaxRecords > maxEventMaxRecords) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"MaxRecords must be between %d and %d", minEventMaxRecords, maxEventMaxRecords)
	}

	return validateEventWindow(in)
}

func validateEventWindow(in *rdsdriver.DescribeEventsInput) error {
	if in.Duration < 0 || in.Duration > maxEventDurationMinutes {
		return cerrors.Newf(cerrors.InvalidArgument, "Duration must be between 0 and %d minutes", maxEventDurationMinutes)
	}

	if !in.StartTime.IsZero() && !in.EndTime.IsZero() && in.StartTime.After(in.EndTime) {
		return cerrors.New(cerrors.InvalidArgument, "StartTime must be before EndTime")
	}

	return nil
}

func eventMatches(ev *rdsdriver.Event, in *rdsdriver.DescribeEventsInput, start, end time.Time) bool {
	if ev.Date.Before(start) || ev.Date.After(end) {
		return false
	}

	if in.SourceType != "" && ev.SourceType != in.SourceType {
		return false
	}

	if in.SourceIdentifier != "" && ev.SourceIdentifier != in.SourceIdentifier {
		return false
	}

	return len(in.EventCategories) == 0 || anyIn(in.EventCategories, ev.EventCategories)
}

func cloneEvent(e *rdsdriver.Event) rdsdriver.Event {
	out := *e
	out.EventCategories = cloneSlice(e.EventCategories)

	return out
}

func encodeEventMarker(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(eventMarkerPrefix + strconv.Itoa(offset)))
}

func decodeEventMarker(marker string) (int, error) {
	if marker == "" {
		return 0, nil
	}

	raw, err := base64.StdEncoding.DecodeString(marker)
	if err != nil || !strings.HasPrefix(string(raw), eventMarkerPrefix) {
		return 0, cerrors.New(cerrors.InvalidArgument, "Invalid Marker")
	}

	n, err := strconv.Atoi(strings.TrimPrefix(string(raw), eventMarkerPrefix))
	if err != nil || n < 0 {
		return 0, cerrors.New(cerrors.InvalidArgument, "Invalid Marker")
	}

	return n, nil
}

// recordModifyEvents records the configuration-change events for the attributes
// a ModifyDBInstance actually applied now (deferred changes stay pending and
// emit nothing until they apply).
func (m *Mock) recordModifyEvents(
	ctx context.Context, before, after *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput,
) {
	id, arn := after.ID, after.ARN

	if before.InstanceClass != after.InstanceClass {
		m.recordEvent(ctx, evClassModifying, id, arn)
		m.recordEvent(ctx, evClassModified, id, arn)
	}

	if before.AllocatedStorage != after.AllocatedStorage {
		m.recordEvent(ctx, evStorageModifying, id, arn)
		m.recordEvent(ctx, evStorageModified, id, arn)
	}

	if before.MultiAZ != after.MultiAZ {
		if after.MultiAZ {
			m.recordEvent(ctx, evMultiAZModifying, id, arn)
			m.recordEvent(ctx, evMultiAZModified, id, arn)
		} else {
			m.recordEvent(ctx, evSingleAZModifying, id, arn)
			m.recordEvent(ctx, evSingleAZModified, id, arn)
		}
	}

	if before.DBParameterGroupName != after.DBParameterGroupName {
		m.recordEvent(ctx, evParamGroupApplied, id, arn, after.DBParameterGroupName)
	}

	m.recordBackupAndCredentialEvents(ctx, before, after, input)
}

func (m *Mock) recordBackupAndCredentialEvents(
	ctx context.Context, before, after *rdsdriver.Instance, input *rdsdriver.ModifyInstanceInput,
) {
	switch {
	case before.BackupRetentionPeriod > 0 && after.BackupRetentionPeriod == 0:
		m.recordEvent(ctx, evBackupsDisabled, after.ID, after.ARN)
	case before.BackupRetentionPeriod == 0 && after.BackupRetentionPeriod > 0:
		m.recordEvent(ctx, evBackupsEnabled, after.ID, after.ARN)
	}

	if input.ApplyImmediately && input.MasterUserPassword != "" {
		m.recordEvent(ctx, evMasterReset, after.ID, after.ARN)
	}
}
