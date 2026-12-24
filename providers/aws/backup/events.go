package backup

import (
	"context"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// EventBridge identity of the AWS Backup events. See "Monitoring AWS Backup
// events using Amazon EventBridge" in the AWS Backup developer guide.
const (
	eventSource       = "aws.backup"
	eventBackupJob    = "Backup Job State Change"
	eventCopyJob      = "Copy Job State Change"
	eventRestoreJob   = "Restore Job State Change"
	eventPoint        = "Recovery Point State Change"
	eventTimeFormat   = "2006-01-02T15:04:05.000Z"
	statusDeleting    = "DELETING"
	percentDone       = 100
	noTransferredSize = "0"
)

// notice is one published change: an EventBridge event, a CloudWatch metric and
// possibly an SNS message. It is collected under m.mu and published without it.
type notice struct {
	detailType string
	detail     map[string]any
	resources  []string
	metric     metricPoint
	sns        *snsNotice
}

// SetEventPublisher wires the EventBridge default bus that state changes are
// published to. Safe to leave unset.
func (m *Mock) SetEventPublisher(p awsevents.Publisher) { m.events.SetPublisher(p) }

// publish sends the collected notices. The caller must not hold m.mu.
func (m *Mock) publish(ctx context.Context, notices []notice) {
	for i := range notices {
		n := &notices[i]

		if n.detailType != "" {
			m.events.Emit(ctx, eventSource, n.detailType, n.detail, n.resources...)
		}

		m.publishMetric(ctx, n.metric)
		m.publishSNS(ctx, n.sns)
	}
}

// expiredPoint is a recovery point whose retention ended, to be discarded.
type expiredPoint struct {
	resourceType, snapshotArn string
}

// sync brings published state up to date with the clock: it publishes every
// state a job or recovery point entered since the last call and deletes the
// recovery points whose retention has ended. It runs on every scheduler Tick
// and on the API calls that read jobs or recovery points. It reports whether
// anything changed.
func (m *Mock) sync(ctx context.Context) bool {
	now := m.now()

	m.mu.Lock()
	notices := m.collectJobs(now)
	pointNotices, expired := m.collectPoints(now)
	m.purgeHolds(now)
	m.mu.Unlock()

	for _, e := range expired {
		_ = m.discard(ctx, e.resourceType, e.snapshotArn)
	}

	notices = append(notices, pointNotices...)
	m.publish(ctx, notices)

	return len(notices) > 0
}

// Tick publishes state changes that nobody polled for. It has the
// config.Tickable signature of the shared serve scheduler.
func (m *Mock) Tick(_ time.Time) bool { return m.sync(context.Background()) }

// collectJobs advances every job's published state. The caller holds m.mu.
func (m *Mock) collectJobs(now time.Time) []notice {
	var out []notice

	backups := m.backupJobs.SortedValues()
	for i := range backups {
		r := &backups[i]
		for _, s := range r.Timeline.advance(driver.StateCreated, now) {
			out = append(out, m.backupNotice(r, s))
			m.backupJobs.Set(r.Job.BackupJobID, *r)
		}
	}

	copies := m.copyJobs.SortedValues()
	for i := range copies {
		r := &copies[i]
		for _, s := range r.Timeline.advance(driver.StateCreated, now) {
			out = append(out, m.copyNotice(r, s))
			m.copyJobs.Set(r.Job.CopyJobID, *r)
		}
	}

	restores := m.restoreJobs.SortedValues()
	for i := range restores {
		r := &restores[i]
		for _, s := range r.Timeline.advance(driver.StatePending, now) {
			out = append(out, m.restoreNotice(r, s))
			m.restoreJobs.Set(r.Job.RestoreJobID, *r)
		}
	}

	return out
}

// collectPoints advances every recovery point's published state and removes the
// ones whose retention has ended. A legal hold keeps those as EXPIRED. The
// caller holds m.mu.
func (m *Mock) collectPoints(now time.Time) (notices []notice, expired []expiredPoint) {
	points := m.points.SortedValues()

	for i := range points {
		r := &points[i]
		v := r.view(now)

		if v.Status == driver.RecoveryPointExpired && !m.held(&r.Point) {
			m.points.Delete(v.RecoveryPointArn)

			expired = append(expired, expiredPoint{resourceType: v.ResourceType, snapshotArn: r.SnapshotArn})
			notices = append(notices, pointNotice(r, now, statusDeleting))

			continue
		}

		changed := false

		if v.Status != r.LastStatus && v.Status != driver.RecoveryPointCreating {
			notices = append(notices, pointNotice(r, now, v.Status))
			r.LastStatus, changed = v.Status, true
		}

		if v.StorageClass == driver.StorageClassCold && !r.ColdPublished {
			notices = append(notices, notice{metric: pointMetric(&r.Point, "Cold")})
			r.ColdPublished, changed = true, true
		}

		if changed {
			m.points.Set(v.RecoveryPointArn, *r)
		}
	}

	return notices, expired
}

func eventTime(t time.Time) string { return t.UTC().Format(eventTimeFormat) }

func isTerminal(state string) bool {
	return state == driver.StateCompleted || state == driver.StateFailed || state == driver.StateAborted
}

// addOutcome adds the members an event only carries once the job has ended.
func addOutcome(detail map[string]any, t *timeline, state string) {
	if !isTerminal(state) {
		return
	}

	detail[detailCompleted] = eventTime(t.DoneAt)

	if t.Message != "" {
		detail["statusMessage"] = t.Message
	}
}

// Event detail members that several events share.
const (
	detailCompleted    = "completionDate"
	detailCreated      = "creationDate"
	detailDestination  = "destinationRecoveryPointArn"
	detailPercent      = "percentDone"
	detailResource     = "resourceArn"
	detailResourceType = "resourceType"
	detailRole         = "iamRoleArn"
	detailSize         = "backupSizeInBytes"
	detailState        = "state"
	detailStatus       = "status"
	detailVaultArn     = "backupVaultArn"
	detailVaultName    = "backupVaultName"
)

func (m *Mock) backupNotice(r *backupJobRecord, state string) notice {
	j := &r.Job
	size, percent, resources := noTransferredSize, 0, []string{}

	if state == driver.StateCompleted {
		size, percent, resources = strconv.FormatInt(j.BackupSizeInBytes, 10), percentDone, []string{j.RecoveryPointArn}
	}

	detail := map[string]any{
		"backupJobId": j.BackupJobID, detailSize: size, "bytesTransferred": size,
		detailVaultArn: j.BackupVaultArn, detailVaultName: j.BackupVaultName,
		detailCreated: eventTime(j.CreationDate), "startBy": eventTime(j.StartBy),
		"expectedCompletionDate": eventTime(j.ExpectedCompletion),
		detailRole:               j.IamRoleArn, detailResource: j.ResourceArn, detailResourceType: j.ResourceType,
		detailState: state, detailPercent: percent,
	}
	addOutcome(detail, &r.Timeline, state)

	return notice{
		detailType: eventBackupJob, detail: detail, resources: resources,
		metric: metricPoint{name: "NumberOfBackupJobs" + title(state), resourceType: j.ResourceType, vault: j.BackupVaultName},
		sns:    m.backupMessage(r, state),
	}
}

func (m *Mock) copyNotice(r *copyJobRecord, state string) notice {
	j := &r.Job
	detail := map[string]any{
		"copyJobId": j.CopyJobID, detailSize: j.BackupSizeInBytes, detailCreated: eventTime(j.CreationDate),
		detailRole: j.IamRoleArn, detailResource: j.ResourceArn, detailResourceType: j.ResourceType,
		"sourceBackupVaultArn": j.SourceBackupVaultArn, "destinationBackupVaultArn": j.DestinationBackupVaultArn,
		detailDestination: map[string]any{}, detailState: state,
	}

	if state == driver.StateCompleted {
		detail[detailDestination] = j.DestinationRecoveryPointArn
	}

	addOutcome(detail, &r.Timeline, state)

	return notice{
		detailType: eventCopyJob, detail: detail, resources: []string{j.SourceRecoveryPointArn},
		metric: metricPoint{name: "NumberOfCopyJobs" + title(state), resourceType: j.ResourceType, vault: r.DestinationVault},
		sns:    m.copyMessage(r, state),
	}
}

func (m *Mock) restoreNotice(r *restoreJobRecord, state string) notice {
	j := &r.Job
	detail := map[string]any{
		"restoreJobId": j.RestoreJobID, detailVaultArn: j.BackupVaultArn, "recoveryPointArn": j.RecoveryPointArn,
		"sourceResourceArn": j.SourceResourceArn, detailSize: strconv.FormatInt(j.BackupSizeInBytes, 10),
		detailCreated: eventTime(j.CreationDate), detailRole: j.IamRoleArn, detailPercent: 0,
		detailResourceType: j.ResourceType, detailStatus: state,
	}

	if state == driver.StateCompleted {
		detail["createdResourceArn"] = j.CreatedResourceArn
	}

	addOutcome(detail, &r.Timeline, state)

	return notice{
		detailType: eventRestoreJob, detail: detail, resources: []string{j.RecoveryPointArn},
		metric: metricPoint{name: "NumberOfRestoreJobs" + title(state), resourceType: j.ResourceType, vault: j.BackupVaultName},
		sns:    m.restoreMessage(r, state),
	}
}

// pointNotice builds the event and metric of a recovery point entering status.
func pointNotice(r *pointRecord, now time.Time, status string) notice {
	p := r.view(now)
	detail := map[string]any{
		detailVaultName: p.BackupVaultName, detailVaultArn: p.BackupVaultArn,
		detailCreated: eventTime(p.CreationDate), detailCompleted: eventTime(p.CompletionDate),
		detailRole: p.IamRoleArn, detailResourceType: p.ResourceType, detailResource: p.ResourceArn,
		detailStatus: status, "isEncrypted": strconv.FormatBool(p.IsEncrypted), "storageClass": p.StorageClass,
	}

	if p.DeleteAt != nil {
		detail["lifecycle"] = map[string]any{"deleteAfterDays": *p.Lifecycle.DeleteAfterDays}
		detail["calculatedLifeCycle"] = map[string]any{"deleteAt": eventTime(*p.DeleteAt)}
	}

	return notice{
		detailType: eventPoint, detail: detail, resources: []string{p.RecoveryPointArn}, metric: pointMetric(p, title(status)),
	}
}
