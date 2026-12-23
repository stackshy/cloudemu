package redshift

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	// maxEventLog bounds the event timeline. The oldest event is dropped first.
	maxEventLog = 1000
	// eventRetention is how far back DescribeEvents can see (14 days).
	eventRetention = 14 * 24 * time.Hour
	// defaultEventWindowMinutes is the DescribeEvents window when neither a
	// duration nor a start time is given (the past hour).
	defaultEventWindowMinutes = 60
	// maxEventDurationMinutes is the largest accepted duration (14 days).
	maxEventDurationMinutes = 20160
	// eventTimeLayout is how Redshift writes times inside event messages.
	eventTimeLayout = "2006-01-02 15:04 UTC"

	severityInfo  = "INFO"
	severityError = "ERROR"

	categoryConfiguration = "configuration"
	categoryManagement    = "management"
	categoryMonitoring    = "monitoring"
	categorySecurity      = "security"
)

// Redshift event IDs cloudemu records, from the event notification reference:
// https://docs.aws.amazon.com/redshift/latest/mgmt/working-with-event-notifications.html
const (
	evParameterUpdated       = "REDSHIFT-EVENT-1002"
	evParameterGroupCreated  = "REDSHIFT-EVENT-1003"
	evParameterGroupDeleted  = "REDSHIFT-EVENT-1004"
	evParameterGroupUpdated  = "REDSHIFT-EVENT-1005"
	evClusterParameterGroup  = "REDSHIFT-EVENT-1001"
	evClusterCreated         = "REDSHIFT-EVENT-2000"
	evClusterDeleted         = "REDSHIFT-EVENT-2001"
	evClusterVPCGroups       = "REDSHIFT-EVENT-2002"
	evResizeStarted          = "REDSHIFT-EVENT-2006"
	evRestoreStarted         = "REDSHIFT-EVENT-2008"
	evSnapshotStarted        = "REDSHIFT-EVENT-2009"
	evSnapshotDeleted        = "REDSHIFT-EVENT-2011"
	evFinalSnapshotStarted   = "REDSHIFT-EVENT-2012"
	evClusterRenamed         = "REDSHIFT-EVENT-2013"
	evClusterTrack           = "REDSHIFT-EVENT-2020"
	evClusterRebooted        = "REDSHIFT-EVENT-3000"
	evResizeDone             = "REDSHIFT-EVENT-3002"
	evRestoreDone            = "REDSHIFT-EVENT-3003"
	evSnapshotDone           = "REDSHIFT-EVENT-3004"
	evFinalSnapshotDone      = "REDSHIFT-EVENT-3005"
	evElasticResizeStarted   = "REDSHIFT-EVENT-3011"
	evElasticResizeDone      = "REDSHIFT-EVENT-3534"
	evScheduledCreated       = "REDSHIFT-EVENT-3614"
	evScheduledSucceeded     = "REDSHIFT-EVENT-3616"
	evPauseStarted           = "REDSHIFT-EVENT-3618"
	evPauseDone              = "REDSHIFT-EVENT-3619"
	evScheduledModified      = "REDSHIFT-EVENT-3626"
	evScheduledDeleted       = "REDSHIFT-EVENT-3627"
	evScheduledFailed        = "REDSHIFT-EVENT-3628"
	evClusterPort            = "REDSHIFT-EVENT-3679"
	evCredentialsUpdated     = "REDSHIFT-EVENT-4000"
	evSecurityGroupCreated   = "REDSHIFT-EVENT-4002"
	evSecurityGroupDeleted   = "REDSHIFT-EVENT-4003"
	evSecurityGroupModified  = "REDSHIFT-EVENT-4004"
	eventMessageTime         = "{time}"
	restartToApplyStaticText = "If you changed only dynamic parameters, associated clusters are being modified now. " +
		"If you changed static parameters, all updates, including dynamic parameters, will be applied when you reboot " +
		"the associated clusters."
)

type eventDef struct {
	sourceType, category, severity, format string
}

// eventDefs maps each event ID to its source type, category, severity and
// message. {time} is replaced by the time of the event.
//
//nolint:gochecknoglobals // static lookup table
var eventDefs = map[string]eventDef{
	evParameterUpdated: {sourceParameterGroup, categoryConfiguration, severityInfo,
		"The parameter %s was updated from %s to %s at {time}."},
	evParameterGroupCreated: {sourceParameterGroup, categoryConfiguration, severityInfo,
		"Cluster parameter group '%s' was created at {time}."},
	evParameterGroupDeleted: {sourceParameterGroup, categoryConfiguration, severityInfo,
		"Cluster parameter group '%s' was deleted at {time}."},
	evParameterGroupUpdated: {sourceParameterGroup, categoryConfiguration, severityInfo,
		"Cluster parameter group '%s' was updated at {time}. " + restartToApplyStaticText},
	evClusterParameterGroup: {sourceCluster, categoryConfiguration, severityInfo,
		"Your Amazon Redshift cluster '%s' was modified to use parameter group '%s' at {time}."},
	evClusterCreated: {sourceCluster, categoryManagement, severityInfo,
		"Amazon Redshift cluster '%s' has been created at {time} and is ready for use."},
	evClusterDeleted: {sourceCluster, categoryManagement, severityInfo,
		"Amazon Redshift cluster '%s' has been deleted at {time}. A final snapshot %s saved."},
	evClusterVPCGroups: {sourceCluster, categoryManagement, severityInfo,
		"VPC security groups for cluster '%s' updated at {time}."},
	evResizeStarted: {sourceCluster, categoryManagement, severityInfo,
		"Cluster '%s' resize started at {time}. Cluster is in read-only mode."},
	evRestoreStarted: {sourceCluster, categoryManagement, severityInfo,
		"Your restore operation to create a new Amazon Redshift cluster '%s' snapshot '%s' was started at {time}. " +
			"To monitor restore progress, please visit the AWS Management Console."},
	evSnapshotStarted: {sourceClusterSnapshot, categoryManagement, severityInfo,
		"A user snapshot '%s' for Amazon Redshift cluster '%s' started at {time}. " +
			"To monitor snapshot progress, please visit the AWS Management Console."},
	evSnapshotDeleted: {sourceClusterSnapshot, categoryManagement, severityInfo,
		"The cluster snapshot '%s' for Amazon Redshift cluster '%s' was deleted at {time}."},
	evFinalSnapshotStarted: {sourceClusterSnapshot, categoryManagement, severityInfo,
		"The final snapshot '%s' for Amazon Redshift cluster '%s' was started at {time}."},
	evClusterRenamed: {sourceCluster, categoryManagement, severityInfo,
		"Your Amazon Redshift cluster '%s' was renamed at {time}."},
	evClusterTrack: {sourceCluster, categoryManagement, severityInfo,
		"Your Amazon Redshift cluster %s's track has been modified from '%s' to '%s'."},
	evClusterRebooted: {sourceCluster, categoryMonitoring, severityInfo,
		"Your Amazon Redshift cluster '%s' was rebooted at {time}."},
	evResizeDone: {sourceCluster, categoryMonitoring, severityInfo,
		"The resize for your Amazon Redshift cluster '%s' is complete and your cluster is available for reads and writes. " +
			"The resize was initiated at %s and took %.2f hours to complete."},
	evRestoreDone: {sourceCluster, categoryMonitoring, severityInfo,
		"Amazon Redshift cluster '%s' was successfully created from snapshot '%s' and is available for use."},
	evSnapshotDone: {sourceClusterSnapshot, categoryMonitoring, severityInfo,
		"The user snapshot '%s' for your Amazon Redshift cluster '%s' completed successfully at {time}."},
	evFinalSnapshotDone: {sourceClusterSnapshot, categoryMonitoring, severityInfo,
		"The final snapshot '%s' for Amazon Redshift cluster '%s' completed successfully at {time}."},
	evElasticResizeStarted: {sourceCluster, categoryManagement, severityInfo,
		"Elastic resize for Amazon Redshift cluster '%s' started at {time}. We will hold the database connections during " +
			"resize. Some queries and connections may be terminated or timed out during this operation."},
	evElasticResizeDone: {sourceCluster, categoryMonitoring, severityInfo,
		"The elastic resize for Amazon Redshift cluster '%s' completed at {time}. The cluster is now available for read and " +
			"write operations while we transfer data. Some queries may take longer to finish until data transfer is complete."},
	evScheduledCreated: {sourceScheduledAction, categoryManagement, severityInfo,
		"The scheduled action '%s' was created at {time}.%s"},
	evScheduledSucceeded: {sourceScheduledAction, categoryMonitoring, severityInfo,
		"The scheduled action '%s' at {time} finished with 'SUCCEEDED' status."},
	evPauseStarted: {sourceCluster, categoryMonitoring, severityInfo,
		"The cluster '%s' pause operation started at {time}."},
	evPauseDone: {sourceCluster, categoryMonitoring, severityInfo,
		"Amazon Redshift cluster '%s' was successfully paused at {time}."},
	evScheduledModified: {sourceScheduledAction, categoryManagement, severityInfo,
		"The scheduled action '%s' was modified at {time}.%s"},
	evScheduledDeleted: {sourceScheduledAction, categoryManagement, severityInfo,
		"Scheduled action '%s' was deleted at {time}."},
	evScheduledFailed: {sourceScheduledAction, categoryMonitoring, severityError,
		"The scheduled action '%s' at {time} finished with 'FAILED' status."},
	evClusterPort: {sourceCluster, categoryConfiguration, severityInfo,
		"The port of Amazon Redshift cluster '%s' modified successfully."},
	evCredentialsUpdated: {sourceCluster, categorySecurity, severityInfo,
		"Your admin credentials for your Amazon Redshift cluster '%s' were updated at {time}."},
	evSecurityGroupCreated: {sourceSecurityGroup, categorySecurity, severityInfo,
		"Cluster security group '%s' was created."},
	evSecurityGroupDeleted: {sourceSecurityGroup, categorySecurity, severityInfo,
		"Cluster security group '%s' was deleted."},
	evSecurityGroupModified: {sourceSecurityGroup, categorySecurity, severityInfo,
		"Cluster security group '%s' was changed at {time}. Changes will be automatically applied to all associated clusters."},
}

// Event is one entry of the Redshift event timeline.
type Event struct {
	EventID          string
	SourceIdentifier string
	SourceType       string
	Message          string
	EventCategories  []string
	Severity         string
	Date             time.Time
}

// DescribeEventsInput filters DescribeEvents. Zero values mean no filter.
type DescribeEventsInput struct {
	SourceIdentifier string
	SourceType       string
	StartTime        time.Time
	EndTime          time.Time
	// Duration is the window length in minutes.
	Duration int
}

// SNSPublisher publishes a message to an SNS topic by ARN.
type SNSPublisher interface {
	PublishExternal(ctx context.Context, topicARN, message string) error
}

// pendingDelivery is a notification waiting to be published. An event that is
// still ahead (a cluster that is still being created) waits until due.
type pendingDelivery struct {
	topicARN string
	sourceID string
	message  string
	due      time.Time
}

// eventState is the event timeline and the notifications not yet published.
// It has its own lock, taken after Mock.mu when both are needed.
type eventState struct {
	mu      sync.Mutex
	log     []Event
	pending []pendingDelivery
	sns     SNSPublisher
}

// SetSNSPublisher wires the SNS backend that receives event subscription
// notifications. Without it events are recorded but not delivered.
func (m *Mock) SetSNSPublisher(p SNSPublisher) {
	m.events.mu.Lock()
	defer m.events.mu.Unlock()

	m.events.sns = p
}

// recordEvent adds an event that happens now.
func (m *Mock) recordEvent(id, sourceID string, args ...any) {
	m.recordEventAfter(0, id, sourceID, args...)
}

// recordEventAfter adds an event that happens once delay has passed, such as
// "created" for a cluster still in its creating window. Readers and
// subscribers see it only from then on. It never publishes, so it is safe to
// call with m.mu held; callers publish with flushEvents after releasing it.
func (m *Mock) recordEventAfter(delay time.Duration, id, sourceID string, args ...any) {
	def, ok := eventDefs[id]
	if !ok {
		return
	}

	at := m.opts.Clock.Now().UTC().Add(delay)
	ev := Event{
		EventID:          id,
		SourceIdentifier: sourceID,
		SourceType:       def.sourceType,
		Message:          fmt.Sprintf(strings.ReplaceAll(def.format, eventMessageTime, at.Format(eventTimeLayout)), args...),
		EventCategories:  []string{def.category},
		Severity:         def.severity,
		Date:             at,
	}
	subs := m.eventSubs.SortedValues()

	m.events.mu.Lock()
	defer m.events.mu.Unlock()

	m.events.log = append(m.events.log, ev)
	if over := len(m.events.log) - maxEventLog; over > 0 {
		m.events.log = slices.Clone(m.events.log[over:])
	}

	for i := range subs {
		if subscriptionMatches(&subs[i], &ev) {
			m.events.pending = append(m.events.pending,
				pendingDelivery{topicARN: subs[i].SnsTopicARN, sourceID: sourceID, message: notificationBody(&ev), due: at})
		}
	}
}

// dropFutureEvents removes the events of a source that have not happened yet,
// such as "created" for a cluster deleted while it was still being created.
func (m *Mock) dropFutureEvents(sourceID string) {
	now := m.opts.Clock.Now()

	m.events.mu.Lock()
	defer m.events.mu.Unlock()

	m.events.log = slices.DeleteFunc(m.events.log, func(e Event) bool {
		return e.SourceIdentifier == sourceID && e.Date.After(now)
	})
	m.events.pending = slices.DeleteFunc(m.events.pending, func(p pendingDelivery) bool {
		return p.sourceID == sourceID && p.due.After(now)
	})
}

// flushEvents publishes the notifications that are due. Call it with no lock
// held: SNS delivery takes its own locks and may call back.
func (m *Mock) flushEvents(ctx context.Context) {
	now := m.opts.Clock.Now()

	m.events.mu.Lock()

	var due, later []pendingDelivery

	for _, p := range m.events.pending {
		if p.due.After(now) {
			later = append(later, p)
		} else {
			due = append(due, p)
		}
	}

	m.events.pending = later
	pub := m.events.sns
	m.events.mu.Unlock()

	if pub == nil {
		return
	}

	for _, p := range due {
		_ = pub.PublishExternal(ctx, p.topicARN, p.message)
	}
}

// subscriptionMatches reports whether sub wants ev. An empty source type,
// source list or category list matches everything. The severity must be equal.
func subscriptionMatches(sub *EventSubscription, ev *Event) bool {
	if !sub.Enabled || sub.Severity != ev.Severity {
		return false
	}

	if sub.SourceType != "" && sub.SourceType != ev.SourceType {
		return false
	}

	if len(sub.SourceIDs) > 0 && !slices.Contains(sub.SourceIDs, ev.SourceIdentifier) {
		return false
	}

	return len(sub.EventCategories) == 0 || slices.ContainsFunc(sub.EventCategories, func(c string) bool {
		return slices.Contains(ev.EventCategories, c)
	})
}

// notificationBody renders the SNS message for an event. AWS does not document
// the body, so this follows the layout RDS notifications use here.
func notificationBody(ev *Event) string {
	b, _ := json.Marshal(struct {
		EventSource  string `json:"Event Source"`
		EventTime    string `json:"Event Time"`
		SourceID     string `json:"Source ID"`
		EventID      string `json:"Event ID"`
		Severity     string `json:"Severity"`
		EventMessage string `json:"Event Message"`
	}{
		EventSource:  ev.SourceType,
		EventTime:    ev.Date.Format("2006-01-02 15:04:05.000"),
		SourceID:     ev.SourceIdentifier,
		EventID:      ev.EventID,
		Severity:     ev.Severity,
		EventMessage: ev.Message,
	})

	return string(b)
}

// DescribeEvents returns the matching events, oldest first. The window is the
// past hour unless a duration or start time is given, and never reaches back
// more than 14 days.
func (m *Mock) DescribeEvents(_ context.Context, in *DescribeEventsInput) ([]Event, error) {
	if err := validateEventQuery(in); err != nil {
		return nil, err
	}

	start, end := eventWindow(in, m.opts.Clock.Now().UTC())

	m.events.mu.Lock()
	defer m.events.mu.Unlock()

	out := make([]Event, 0)

	for i := range m.events.log {
		ev := m.events.log[i]
		if ev.Date.Before(start) || ev.Date.After(end) ||
			(in.SourceType != "" && ev.SourceType != in.SourceType) ||
			(in.SourceIdentifier != "" && ev.SourceIdentifier != in.SourceIdentifier) {
			continue
		}

		ev.EventCategories = cloneStrings(ev.EventCategories)
		out = append(out, ev)
	}

	slices.SortStableFunc(out, func(a, b Event) int { return a.Date.Compare(b.Date) })

	return out, nil
}

func eventWindow(in *DescribeEventsInput, now time.Time) (start, end time.Time) {
	end = in.EndTime
	if end.IsZero() || end.After(now) {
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

	return start, end
}

func validateEventQuery(in *DescribeEventsInput) error {
	if in.SourceType != "" {
		if _, ok := eventSourceTypes[in.SourceType]; !ok {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid SourceType %q", in.SourceType)
		}
	} else if in.SourceIdentifier != "" {
		return rdbdriver.NewParameterCombinationError("SourceType must be supplied when SourceIdentifier is supplied")
	}

	if in.Duration < 0 || in.Duration > maxEventDurationMinutes {
		return cerrors.Newf(cerrors.InvalidArgument, "Duration must be between 0 and %d minutes", maxEventDurationMinutes)
	}

	if !in.StartTime.IsZero() && !in.EndTime.IsZero() && in.StartTime.After(in.EndTime) {
		return cerrors.New(cerrors.InvalidArgument, "StartTime must be before EndTime")
	}

	return nil
}
