package backup

import (
	"context"
	"fmt"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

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
