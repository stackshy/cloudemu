package backup

import (
	"context"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// copyJobRecord is one stored copy job. It lives in the source Region.
type copyJobRecord struct {
	Job      driver.CopyJob `json:"job"`
	Timeline timeline       `json:"timeline"`
	// SourceVault and DestinationVault are the names of the two vaults.
	SourceVault      string `json:"sourceVault"`
	DestinationVault string `json:"destinationVault"`
}

// view renders the job as it stands at now. The destination recovery point is
// reported once the copy is complete.
func (r *copyJobRecord) view(now time.Time) *driver.CopyJob {
	j := r.Job
	j.DestinationLifecycle = copyLifecycle(r.Job.DestinationLifecycle)
	j.State = r.Timeline.state(driver.StateCreated, now)
	j.StatusMessage = r.Timeline.message(now)
	j.CompletionDate = r.Timeline.completed(now)
	j.MessageCategory = messageCategory(j.State)

	if j.State != driver.StateCompleted {
		j.DestinationRecoveryPointArn = ""
	}

	return &j
}

// destination resolves a destination vault ARN to the mock of its Region and
// the vault.
func (m *Mock) destination(arn string) (*Mock, driver.Vault, error) {
	a, ok := parseARN(arn)
	name, isVault := strings.CutPrefix(a.resource, kindVault+":")

	if !ok || !isVault || a.service != serviceName {
		return nil, driver.Vault{}, invalidParam("Invalid destination backup vault ARN: %s", arn)
	}

	if a.account != m.opts.AccountID && m.globalSettings().Settings[settingCrossAccount] != valueTrue {
		return nil, driver.Vault{}, invalidRequest("Cross-account backup is not enabled")
	}

	dst := m.account.region(a.region)
	if dst == nil || a.account != m.opts.AccountID {
		return nil, driver.Vault{}, notFound("Backup vault %s not found", arn)
	}

	v, ok := dst.vaults.Get(name)
	if !ok {
		return nil, driver.Vault{}, notFound("Backup vault %s not found", arn)
	}

	return dst, v, nil
}

func validateCopyJob(in *driver.StartCopyJobInput) error {
	if err := requireParams("RecoveryPointArn", in.RecoveryPointArn, "SourceBackupVaultName", in.SourceBackupVaultName,
		"DestinationBackupVaultArn", in.DestinationBackupVaultArn, "IamRoleArn", in.IamRoleArn); err != nil {
		return err
	}

	if err := validateRoleARN(in.IamRoleArn); err != nil {
		return err
	}

	return validateLifecycle(in.Lifecycle)
}

// reserveCopyJob stores the job before the copy is made. fresh is false when
// the idempotency token already started a job.
func (m *Mock) reserveCopyJob(in *driver.StartCopyJobInput, dst *driver.Vault) (rec copyJobRecord, src pointRecord, fresh bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if r, ok := byToken(m.copyJobs.SortedValues(), in.IdempotencyToken, func(r *copyJobRecord) string { return r.Timeline.Token }); ok {
		return r, src, false, nil
	}

	src, err = m.getPoint(in.SourceBackupVaultName, in.RecoveryPointArn)
	if err != nil {
		return rec, src, false, err
	}

	now := m.now()
	if status := src.view(now).Status; status != driver.RecoveryPointCompleted {
		return rec, src, false, invalidRequest("Recovery point %s is in status %s and cannot be copied", in.RecoveryPointArn, status)
	}

	if src.view(now).StorageClass == driver.StorageClassCold {
		return rec, src, false, invalidRequest("Recovery point %s is in cold storage and cannot be copied", in.RecoveryPointArn)
	}

	if !supportsCopy(src.Point.ResourceType, src.Managed) {
		return rec, src, false, invalidRequest(
			"Recovery point %s cannot be copied: AWS Backup does not fully manage it", in.RecoveryPointArn)
	}

	// A copy keeps the retention of its source unless the request sets one.
	lifecycle := in.Lifecycle
	if lifecycle == nil {
		lifecycle = src.Point.Lifecycle
	}

	rec = copyJobRecord{
		SourceVault: in.SourceBackupVaultName, DestinationVault: dst.Name,
		Timeline: m.newTimeline(now, in.IdempotencyToken),
		Job: driver.CopyJob{
			CopyJobID:                 idgen.UUID(),
			SourceBackupVaultArn:      src.Point.BackupVaultArn,
			SourceRecoveryPointArn:    in.RecoveryPointArn,
			DestinationBackupVaultArn: dst.Arn,
			DestinationLifecycle:      copyLifecycle(lifecycle),
			ResourceArn:               src.Point.ResourceArn,
			ResourceType:              src.Point.ResourceType,
			ResourceName:              src.Point.ResourceName,
			IamRoleArn:                in.IamRoleArn,
			BackupSizeInBytes:         src.Point.BackupSizeInBytes,
			CreationDate:              now,
		},
	}

	if msg := retentionViolation(dst, lifecycle); msg != "" {
		rec.Timeline.fail(msg)
	}

	m.copyJobs.Set(rec.Job.CopyJobID, rec)

	return rec, src, true, nil
}

// StartCopyJob copies a recovery point into another vault, in this Region or
// another one of the same account.
func (m *Mock) StartCopyJob(ctx context.Context, in *driver.StartCopyJobInput) (*driver.CopyJob, error) {
	in = orEmpty(in)

	if err := validateCopyJob(in); err != nil {
		return nil, err
	}

	req := *in
	req.Lifecycle = newLifecycle(in.Lifecycle)
	in = &req

	m.sync(ctx)

	dst, vault, err := m.destination(in.DestinationBackupVaultArn)
	if err != nil {
		return nil, err
	}

	rec, src, fresh, err := m.reserveCopyJob(in, &vault)
	if err != nil {
		return nil, err
	}

	if fresh && rec.Timeline.Outcome == "" {
		arn, err := m.copyPoint(ctx, &rec, &src, dst)
		m.settleCopyJob(rec.Job.CopyJobID, arn, err)
		dst.sync(ctx)
	}

	return m.DescribeCopyJob(ctx, rec.Job.CopyJobID)
}

// copyPoint makes the copy and stores the new recovery point in dst. The copy
// keeps the creation date of its source, which its lifecycle counts from.
func (m *Mock) copyPoint(ctx context.Context, rec *copyJobRecord, src *pointRecord, dst *Mock) (string, error) {
	resourceType := rec.Job.ResourceType

	from, to := m.backends[resourceType], dst.backends[resourceType]
	if from == nil || to == nil {
		return "", errors.Newf(errors.FailedPrecondition, "cloudemu does not emulate backups of %s resources", resourceType)
	}

	snapshotArn := src.SnapshotArn

	if snapshotArn != "" {
		var err error
		if snapshotArn, err = from.CopyTo(ctx, snapshotArn, rec.Job.CopyJobID, src.Point.Tags, to); err != nil {
			return "", err
		}
	}

	arn := snapshotArn
	if src.Managed {
		arn = dst.recoveryPointARN()
	}

	next := pointRecord{
		SnapshotArn: snapshotArn, Managed: src.Managed, ResourceTags: copyTags(src.ResourceTags), Point: *src.view(m.now()),
	}
	next.Point.RecoveryPointArn = arn
	next.Point.SourceBackupVaultArn = src.Point.BackupVaultArn
	next.Point.IamRoleArn = rec.Job.IamRoleArn
	next.Point.Lifecycle = copyLifecycle(rec.Job.DestinationLifecycle)
	next.Point.CompletionDate = rec.Timeline.DoneAt
	next.Point.LastRestoreTime = nil

	if !dst.addPoint(&next, rec.DestinationVault) {
		_ = dst.discard(ctx, resourceType, snapshotArn)

		return "", errors.Newf(errors.NotFound, "Backup vault %s not found", rec.Job.DestinationBackupVaultArn)
	}

	return arn, nil
}

// addPoint stores a copied recovery point, unless its vault is gone.
func (m *Mock) addPoint(r *pointRecord, vaultName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	v, ok := m.vaults.Get(vaultName)
	if !ok {
		return false
	}

	r.placeIn(&v, r.Point.IsEncrypted, r.Point.EncryptionKeyArn)
	m.points.Set(r.Point.RecoveryPointArn, *r)

	return true
}

func (m *Mock) settleCopyJob(id, arn string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, ok := m.copyJobs.Get(id)
	if !ok {
		return
	}

	if err != nil {
		r.Timeline.fail(errors.Message(err))
	} else {
		r.Job.DestinationRecoveryPointArn = arn
		r.Timeline.succeed()
	}

	m.copyJobs.Set(id, r)
}

// DescribeCopyJob returns a job by id.
func (m *Mock) DescribeCopyJob(ctx context.Context, id string) (*driver.CopyJob, error) {
	m.sync(ctx)

	r, ok := m.copyJobs.Get(id)
	if !ok {
		return nil, notFound("Copy job %s not found", id)
	}

	return r.view(m.now()), nil
}

// ListCopyJobs returns a page of the copy jobs started here, newest first.
func (m *Mock) ListCopyJobs(
	ctx context.Context, filter *driver.JobFilter, page driver.Page,
) (jobs []*driver.CopyJob, nextToken string, err error) {
	filter = orEmpty(filter)

	if err := validateFilter(filter, copyJobStates()); err != nil {
		return nil, "", err
	}

	m.sync(ctx)

	now := m.now()
	all := m.copyJobs.SortedValues()
	out := make([]*driver.CopyJob, 0, len(all))

	for i := range all {
		j := all[i].view(now)
		facts := jobFacts{
			state: j.State, resourceArn: j.ResourceArn, resourceType: j.ResourceType,
			created: j.CreationDate, completed: j.CompletionDate,
		}

		if matches(filter.DestinationVaultArn, j.DestinationBackupVaultArn) &&
			matches(filter.SourceRecoveryPointArn, j.SourceRecoveryPointArn) && m.matchJob(filter, &facts) {
			out = append(out, j)
		}
	}

	newestFirst(out, func(j *driver.CopyJob) (time.Time, string) { return j.CreationDate, j.CopyJobID })

	return pageOf(out, page)
}
