package backup

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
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

	notices = append(notices, pointNotices...)
	changed := len(notices) > 0

	for i := range expired {
		n, deleted := m.removeExpired(ctx, &expired[i], now)
		notices = append(notices, n...)
		changed = changed || deleted || len(n) > 0
	}

	m.publish(ctx, notices)

	return changed
}

// removeExpired deletes a recovery point that collectPoints marked. One whose
// snapshot cannot be deleted stays EXPIRED, and the next sync tries it again.
// Nothing is published about the partial backup of a stopped job.
func (m *Mock) removeExpired(ctx context.Context, r *pointRecord, now time.Time) (notices []notice, deleted bool) {
	err := m.finishDelete(ctx, r)

	switch {
	case r.Abandoned:
	case err == nil:
		notices = append(notices, pointNotice(r, now, driver.RecoveryPointDeleting))
	case r.LastStatus != driver.RecoveryPointExpired:
		m.mu.Lock()
		m.points.Update(r.Point.RecoveryPointArn, func(p pointRecord) pointRecord {
			p.LastStatus = driver.RecoveryPointExpired

			return p
		})
		m.mu.Unlock()

		notices = append(notices, pointNotice(r, now, driver.RecoveryPointExpired))
	}

	return notices, err == nil
}

// Tick publishes state changes that nobody polled for. It has the
// config.Tickable signature of the shared serve scheduler.
func (m *Mock) Tick(ctx context.Context, _ time.Time) bool {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return m.sync(ctx)
}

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

// collectPoints advances every recovery point's published state and marks the
// ones whose retention has ended for deletion. A legal hold keeps those as
// EXPIRED. The caller holds m.mu and deletes the marked ones.
func (m *Mock) collectPoints(now time.Time) (notices []notice, expired []pointRecord) {
	points := m.points.SortedValues()

	for i := range points {
		r := &points[i]
		if r.Deleting {
			continue
		}

		if m.isExpired(r, now) {
			m.markDeleting(r)

			expired = append(expired, *r)

			continue
		}

		notices = append(notices, m.collectPoint(r, now)...)
	}

	return notices, expired
}

// isExpired reports whether a recovery point is to be deleted now.
func (m *Mock) isExpired(r *pointRecord, now time.Time) bool {
	return r.Abandoned || (r.view(now).Status == driver.RecoveryPointExpired && !m.held(&r.Point))
}

// collectPoint advances the published state of one recovery point. The caller
// holds m.mu.
func (m *Mock) collectPoint(r *pointRecord, now time.Time) (notices []notice) {
	v, changed := r.view(now), false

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

	return notices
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
	detailPointArn     = "recoveryPointArn"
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
		"restoreJobId": j.RestoreJobID, detailVaultArn: j.BackupVaultArn, detailPointArn: j.RecoveryPointArn,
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

const (
	snsSubject = "Notification from AWS Backup"

	jobBackup  = "BACKUP_JOB"
	jobCopy    = "COPY_JOB"
	jobRestore = "RESTORE_JOB"
)

// SNSPublisher delivers a vault notification to an SNS topic.
type SNSPublisher interface {
	PublishBackupNotification(ctx context.Context, topicArn, subject, message string, attributes map[string]string) error
}

// SetSNS wires the SNS backend vault notifications are sent to. Nil-safe: with
// none wired nothing is sent.
func (m *Mock) SetSNS(p SNSPublisher) { m.sns = p }

// snsNotice is one message for a vault's topic.
type snsNotice struct {
	topicArn, message string
	attributes        map[string]string
}

func (m *Mock) publishSNS(ctx context.Context, n *snsNotice) {
	if m.sns == nil || n == nil {
		return
	}

	_ = m.sns.PublishBackupNotification(ctx, n.topicArn, snsSubject, n.message, n.attributes)
}

// vaultEvents returns the BackupVaultEvents a job entering a state triggers.
// COMPLETED fires however the job ends.
func vaultEvents(job, state string) []string {
	switch state {
	case driver.StateRunning:
		return []string{job + "_STARTED"}
	case driver.StateCompleted:
		return []string{job + "_COMPLETED", job + "_SUCCESSFUL"}
	case driver.StateFailed:
		return []string{job + "_COMPLETED", job + "_FAILED"}
	case driver.StateAborted:
		return []string{job + "_COMPLETED"}
	default:
		return nil
	}
}

// vaultMessage builds the message for a vault's topic, or nil when the vault
// does not subscribe to the state.
func (m *Mock) vaultMessage(vaultName, job, state, id, started, message string) *snsNotice {
	v, ok := m.vaults.Get(vaultName)
	if !ok || v.SNSTopicArn == "" {
		return nil
	}

	if !slices.ContainsFunc(vaultEvents(job, state), func(e string) bool { return slices.Contains(v.BackupVaultEvents, e) }) {
		return nil
	}

	return &snsNotice{topicArn: v.SNSTopicArn, message: message, attributes: map[string]string{
		"EventType": job, "State": state, "AccountId": m.opts.AccountID, "Id": id, "StartTime": started,
	}}
}

// outcome words a state the way the documented backup job messages do.
func outcome(state string) string {
	switch state {
	case driver.StateCompleted:
		return "was completed successfully"
	case driver.StateFailed:
		return "failed"
	case driver.StateAborted:
		return "was stopped"
	default:
		return "was started"
	}
}

func (m *Mock) backupMessage(r *backupJobRecord, state string) *snsNotice {
	j := &r.Job
	point := ""

	if state == driver.StateCompleted {
		point = " Recovery point ARN: " + j.RecoveryPointArn + "."
	}

	return m.vaultMessage(j.BackupVaultName, jobBackup, state, j.BackupJobID, eventTime(j.CreationDate),
		fmt.Sprintf("An AWS Backup job %s.%s Resource ARN : %s. BackupJob ID : %s", outcome(state), point, j.ResourceArn, j.BackupJobID))
}

func (m *Mock) copyMessage(r *copyJobRecord, state string) *snsNotice {
	j := &r.Job

	return m.vaultMessage(r.SourceVault, jobCopy, state, j.CopyJobID, eventTime(j.CreationDate),
		fmt.Sprintf("An AWS Backup copy job %s. Recovery point ARN: %s. Resource ARN : %s. CopyJob ID : %s",
			outcome(state), j.SourceRecoveryPointArn, j.ResourceArn, j.CopyJobID))
}

func (m *Mock) restoreMessage(r *restoreJobRecord, state string) *snsNotice {
	j := &r.Job

	return m.vaultMessage(j.BackupVaultName, jobRestore, state, j.RestoreJobID, eventTime(j.CreationDate),
		fmt.Sprintf("An AWS Backup restore job %s. Recovery point ARN: %s. RestoreJob ID : %s",
			outcome(state), j.RecoveryPointArn, j.RestoreJobID))
}

// AWS/Backup metrics count jobs and recovery points by the state they enter, on
// the resource type and vault name dimensions.
const (
	metricsNamespace = "AWS/Backup"
	unitCount        = "Count"
	dimResourceType  = "ResourceType"
	dimVaultName     = "BackupVaultName"
)

// metricPoint is one count of a metric.
type metricPoint struct {
	name, resourceType, vault string
}

// SetMonitoring wires the CloudWatch backend that receives the AWS/Backup
// metrics. Nil-safe: with no backend wired nothing is published.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) { m.monitoring = mon }

// title turns a state such as COMPLETED into its metric name suffix, Completed.
func title(state string) string { return state[:1] + strings.ToLower(state[1:]) }

func pointMetric(p *driver.RecoveryPoint, suffix string) metricPoint {
	return metricPoint{name: "NumberOfRecoveryPoints" + suffix, resourceType: p.ResourceType, vault: p.BackupVaultName}
}

func (m *Mock) publishMetric(ctx context.Context, p metricPoint) {
	if m.monitoring == nil || p.name == "" {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: metricsNamespace, MetricName: p.name, Value: 1, Unit: unitCount, Timestamp: m.now(),
		Dimensions: map[string]string{dimResourceType: p.resourceType, dimVaultName: p.vault},
	}})
}
