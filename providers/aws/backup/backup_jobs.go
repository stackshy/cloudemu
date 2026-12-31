package backup

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// backupJobRecord is one stored backup job.
type backupJobRecord struct {
	Job      driver.BackupJob `json:"job"`
	Timeline timeline         `json:"timeline"`
}

// view renders the job as it stands at now. The size is reported once the
// backup is complete.
func (r *backupJobRecord) view(now time.Time) *driver.BackupJob {
	j := r.Job
	j.Lifecycle = copyLifecycle(r.Job.Lifecycle)
	j.BackupOptions = copyTags(r.Job.BackupOptions)
	j.State = r.Timeline.state(driver.StateCreated, now)
	j.StatusMessage = r.Timeline.message(now)
	j.InitiationDate = r.Timeline.initiated(now)
	j.CompletionDate = r.Timeline.completed(now)
	j.PercentDone = progress(j.State)
	j.MessageCategory = messageCategory(j.State)

	if j.State != driver.StateCompleted {
		j.BackupSizeInBytes = 0
	}

	return &j
}

// validateBackupJob checks a request and returns its resource ARN's fields and
// resource type.
func (m *Mock) validateBackupJob(in *driver.StartBackupJobInput) (string, error) {
	if err := requireParams("BackupVaultName", in.BackupVaultName, "ResourceArn", in.ResourceArn, "IamRoleArn", in.IamRoleArn); err != nil {
		return "", err
	}

	if err := firstError(
		validateRoleARN(in.IamRoleArn), validateWindows(in.StartWindowMinutes, in.CompleteWindowMinutes), validateLifecycle(in.Lifecycle),
	); err != nil {
		return "", err
	}

	if err := checkEmulated(in); err != nil {
		return "", err
	}

	arn, ok := parseARN(in.ResourceArn)
	if !ok {
		return "", invalidParam("Invalid resource ARN: %s", in.ResourceArn)
	}

	resourceType := resourceTypeOf(arn)
	if resourceType == "" {
		return "", invalidParam("Invalid or unsupported resource ARN: %s", in.ResourceArn)
	}

	// Some ARNs, such as an S3 bucket's, name no Region or account.
	if !matches(arn.region, m.opts.Region) || !matches(arn.account, m.opts.AccountID) {
		return "", notFound("Resource %s not found", in.ResourceArn)
	}

	return resourceType, nil
}

// checkEmulated refuses the options of a backup job that the emulator would
// otherwise leave out without a word.
func checkEmulated(in *driver.StartBackupJobInput) error {
	switch in.Index {
	case "", "DISABLED":
	case "ENABLED":
		return invalidRequest("cloudemu does not emulate recovery point indexes")
	default:
		return invalidParam("Invalid Index: %s", in.Index)
	}

	if in.LogicallyAirGappedBackupVaultArn != "" {
		return invalidRequest("cloudemu does not emulate logically air-gapped vaults")
	}

	return nil
}

// describeResource looks a resource up in its backend. It returns nil for a type
// that has no backend.
func (m *Mock) describeResource(ctx context.Context, resourceType, arn string) (*Resource, error) {
	backend := m.backends[resourceType]
	if backend == nil {
		return nil, nil //nolint:nilnil // nil means the type has no backend, which is not an error
	}

	res, err := backend.Describe(ctx, arn)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, notFound("Resource %s not found", arn)
		}

		return nil, invalidRequest("%s", errors.Message(err))
	}

	return res, nil
}

// reserveBackupJob stores the job before its snapshot is taken, so a concurrent
// request with the same idempotency token finds it. fresh is false when the
// token already started a job.
func (m *Mock) reserveBackupJob(
	in *driver.StartBackupJobInput, resourceType string, res *Resource,
) (rec backupJobRecord, managed, fresh bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	v, ok := m.vaults.Get(in.BackupVaultName)
	if !ok {
		return rec, false, false, notFound("Backup vault %s not found", in.BackupVaultName)
	}

	if r, ok := m.startedBackupJob(in.IdempotencyToken); ok {
		return r, false, false, nil
	}

	if !m.region.Load().OptInPreference[resourceType] {
		return rec, false, false, invalidRequest("The service opt-in for %s is disabled in this Region", resourceType)
	}

	now := m.now()
	rec = backupJobRecord{Timeline: m.newTimeline(now, in.IdempotencyToken), Job: driver.BackupJob{
		BackupJobID:        idgen.UUID(),
		BackupVaultName:    v.Name,
		BackupVaultArn:     v.Arn,
		ResourceArn:        in.ResourceArn,
		ResourceType:       resourceType,
		IamRoleArn:         in.IamRoleArn,
		Lifecycle:          copyLifecycle(in.Lifecycle),
		BackupOptions:      copyTags(in.BackupOptions),
		CreationDate:       now,
		StartBy:            now.Add(windowOr(in.StartWindowMinutes, defaultStartWindow)),
		ExpectedCompletion: now.Add(windowOr(in.CompleteWindowMinutes, defaultCompleteWindow)),
	}}

	if res == nil {
		rec.Timeline.fail("cloudemu does not emulate backups of " + resourceType + " resources")
	} else {
		rec.Job.ResourceName = res.Name
		rec.Job.BackupSizeInBytes = res.SizeBytes

		if msg := retentionViolation(&v, in.Lifecycle); msg != "" {
			rec.Timeline.fail(msg)
		}
	}

	m.backupJobs.Set(rec.Job.BackupJobID, rec)

	return rec, m.managed(resourceType), true, nil
}

func windowOr(minutes *int64, fallback time.Duration) time.Duration {
	if minutes == nil {
		return fallback
	}

	return time.Duration(*minutes) * time.Minute
}

// startedBackupJob finds the job that an idempotency token already started.
func (m *Mock) startedBackupJob(token string) (backupJobRecord, bool) {
	return byToken(m.backupJobs.SortedValues(), token, func(r *backupJobRecord) string { return r.Timeline.Token })
}

// StartBackupJob backs a resource up into a vault.
func (m *Mock) StartBackupJob(ctx context.Context, in *driver.StartBackupJobInput) (*driver.BackupJob, error) {
	in = orEmpty(in)

	resourceType, err := m.validateBackupJob(in)
	if err != nil {
		return nil, err
	}

	req := *in
	req.Lifecycle = newLifecycle(in.Lifecycle)
	in = &req

	// A repeated request returns its job even when the resource is gone by now.
	if r, ok := m.startedBackupJob(in.IdempotencyToken); ok {
		return m.DescribeBackupJob(ctx, r.Job.BackupJobID)
	}

	res, err := m.describeResource(ctx, resourceType, in.ResourceArn)
	if err != nil {
		return nil, err
	}

	if res != nil && res.Type != "" {
		resourceType = res.Type
	}

	rec, managed, fresh, err := m.reserveBackupJob(in, resourceType, res)
	if err != nil {
		return nil, err
	}

	if fresh && rec.Timeline.Outcome == "" {
		m.runBackup(ctx, &rec, in, res, managed)
	}

	m.sync(ctx)

	return m.DescribeBackupJob(ctx, rec.Job.BackupJobID)
}

// runBackup takes the snapshot behind a reserved job and settles its outcome.
func (m *Mock) runBackup(ctx context.Context, rec *backupJobRecord, in *driver.StartBackupJobInput, res *Resource, managed bool) {
	id := rec.Job.BackupJobID
	tags := mergeTags(res.Tags, in.RecoveryPointTags)
	backend := m.backends[rec.Job.ResourceType]

	snapshotArn, err := backend.Capture(ctx, in.ResourceArn, id, tags)
	if err != nil {
		m.settleBackupJob(id, func(r *backupJobRecord) { r.Timeline.fail(errors.Message(err)) })

		return
	}

	arn := snapshotArn
	if managed {
		arn = m.recoveryPointARN()
	}

	point := pointRecord{
		SnapshotArn: snapshotArn, Managed: managed, ResourceTags: copyTags(res.Tags),
		Point: driver.RecoveryPoint{
			RecoveryPointArn:  arn,
			ResourceArn:       in.ResourceArn,
			ResourceType:      rec.Job.ResourceType,
			ResourceName:      res.Name,
			IamRoleArn:        in.IamRoleArn,
			BackupSizeInBytes: res.SizeBytes,
			Lifecycle:         copyLifecycle(in.Lifecycle),
			Tags:              tags,
			RestoreMetadata:   copyTags(res.RestoreMetadata),
			CreationDate:      rec.Job.CreationDate,
			CompletionDate:    rec.Timeline.DoneAt,
		},
	}

	stored := false

	m.settleBackupJob(id, func(r *backupJobRecord) {
		v, ok := m.vaults.Get(in.BackupVaultName)
		if !ok {
			r.Timeline.fail("Backup vault " + in.BackupVaultName + " not found")

			return
		}

		point.placeIn(&v, res.Encrypted, res.KmsKeyArn)
		m.points.Set(arn, point)

		stored = true
		r.Job.RecoveryPointArn = arn
		r.Job.IsEncrypted = point.Point.IsEncrypted
		r.Job.EncryptionKeyArn = point.Point.EncryptionKeyArn
		r.Timeline.succeed()
	})

	if !stored {
		_ = m.discard(ctx, rec.Job.ResourceType, snapshotArn)
	}
}

// settleBackupJob applies fn to a job whose outcome is still open. A job that
// was stopped in the meantime is left as it is.
func (m *Mock) settleBackupJob(id string, fn func(*backupJobRecord)) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, ok := m.backupJobs.Get(id)
	if !ok || r.Timeline.Outcome != "" {
		return
	}

	fn(&r)
	m.backupJobs.Set(id, r)
}

func mergeTags(base, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}

	for k, v := range extra {
		out[k] = v
	}

	return out
}

// DescribeBackupJob returns a job by id.
func (m *Mock) DescribeBackupJob(ctx context.Context, id string) (*driver.BackupJob, error) {
	m.sync(ctx)

	r, ok := m.backupJobs.Get(id)
	if !ok {
		return nil, notFound("Backup job %s not found", id)
	}

	return r.view(m.now()), nil
}

// ListBackupJobs returns a page of the last 30 days' jobs, newest first.
func (m *Mock) ListBackupJobs(
	ctx context.Context, filter *driver.JobFilter, page driver.Page,
) (jobs []*driver.BackupJob, nextToken string, err error) {
	filter = orEmpty(filter)

	if err := validateFilter(filter, backupJobStates()); err != nil {
		return nil, "", err
	}

	m.sync(ctx)

	now := m.now()
	all := m.backupJobs.SortedValues()
	out := make([]*driver.BackupJob, 0, len(all))

	for i := range all {
		j := all[i].view(now)
		facts := jobFacts{
			state: j.State, resourceArn: j.ResourceArn, resourceType: j.ResourceType,
			created: j.CreationDate, completed: j.CompletionDate,
		}

		if j.CreationDate.After(now.Add(-jobHistory)) && matches(filter.VaultName, j.BackupVaultName) && m.matchJob(filter, &facts) {
			out = append(out, j)
		}
	}

	newestFirst(out, func(j *driver.BackupJob) (time.Time, string) { return j.CreationDate, j.BackupJobID })

	return pageOf(out, page)
}

// StopBackupJob aborts a job that has not finished and drops its partial backup.
func (m *Mock) StopBackupJob(ctx context.Context, id string) error {
	m.sync(ctx)

	if err := m.abortBackupJob(id); err != nil {
		return err
	}

	m.sync(ctx)

	return nil
}

// abortBackupJob ends a job and abandons its recovery point, which the next sync
// deletes.
func (m *Mock) abortBackupJob(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, ok := m.backupJobs.Get(id)
	if !ok {
		return notFound("Backup job %s not found", id)
	}

	now := m.now()
	if r.Timeline.done(now) {
		return invalidRequest("Backup job %s is in state %s and cannot be stopped", id, r.Timeline.Outcome)
	}

	m.points.Update(r.Job.RecoveryPointArn, func(p pointRecord) pointRecord {
		p.Abandoned = true

		return p
	})

	r.Job.RecoveryPointArn = ""
	r.Timeline.abort(now, "Backup job was stopped by the user")
	m.backupJobs.Set(id, r)

	return nil
}
