package backup

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// restoreJobRecord is one stored restore job.
type restoreJobRecord struct {
	Job      driver.RestoreJob `json:"job"`
	Timeline timeline          `json:"timeline"`
}

// view renders the job as it stands at now. The created resource is reported
// once the restore is complete.
func (r *restoreJobRecord) view(now time.Time) *driver.RestoreJob {
	j := r.Job
	j.Metadata = copyTags(r.Job.Metadata)
	j.Status = r.Timeline.state(driver.StatePending, now)
	j.StatusMessage = r.Timeline.message(now)
	j.CompletionDate = r.Timeline.completed(now)
	j.PercentDone = progress(j.Status)

	if j.Status != driver.StateCompleted {
		j.CreatedResourceArn = ""
	}

	return &j
}

// reserveRestoreJob stores the job before the resource is created. fresh is
// false when the idempotency token already started a job.
func (m *Mock) reserveRestoreJob(in *driver.StartRestoreJobInput) (rec restoreJobRecord, src pointRecord, fresh bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if r, ok := byToken(m.restoreJobs.SortedValues(), in.IdempotencyToken, func(r *restoreJobRecord) string { return r.Timeline.Token }); ok {
		return r, src, false, nil
	}

	src, ok := m.points.Get(in.RecoveryPointArn)
	if !ok {
		return rec, src, false, notFound("Recovery point %s not found", in.RecoveryPointArn)
	}

	now := m.now()
	if status := src.view(now).Status; status != driver.RecoveryPointCompleted {
		return rec, src, false, invalidRequest("Recovery point %s is in status %s and cannot be restored", in.RecoveryPointArn, status)
	}

	if !matches(in.ResourceType, src.Point.ResourceType) {
		return rec, src, false, invalidParam(
			"ResourceType %s does not match the recovery point's type %s", in.ResourceType, src.Point.ResourceType)
	}

	rec = restoreJobRecord{Timeline: m.newTimeline(now, in.IdempotencyToken), Job: driver.RestoreJob{
		RestoreJobID:              idgen.UUID(),
		RecoveryPointArn:          in.RecoveryPointArn,
		RecoveryPointCreationDate: src.Point.CreationDate,
		BackupVaultName:           src.Point.BackupVaultName,
		BackupVaultArn:            src.Point.BackupVaultArn,
		SourceResourceArn:         src.Point.ResourceArn,
		ResourceType:              src.Point.ResourceType,
		IamRoleArn:                in.IamRoleArn,
		Metadata:                  copyTags(in.Metadata),
		BackupSizeInBytes:         src.Point.BackupSizeInBytes,
		CreationDate:              now,
	}}

	m.restoreJobs.Set(rec.Job.RestoreJobID, rec)

	return rec, src, true, nil
}

// StartRestoreJob creates a new resource from a recovery point. Metadata the
// backend rejects as invalid fails the call; any other problem fails the job.
func (m *Mock) StartRestoreJob(ctx context.Context, in *driver.StartRestoreJobInput) (*driver.RestoreJob, error) {
	in = orEmpty(in)

	if err := requireParams("RecoveryPointArn", in.RecoveryPointArn); err != nil {
		return nil, err
	}

	if in.Metadata == nil {
		return nil, missingParam("Metadata is required")
	}

	if in.IamRoleArn != "" {
		if err := validateRoleARN(in.IamRoleArn); err != nil {
			return nil, err
		}
	}

	m.sync(ctx)

	rec, src, fresh, err := m.reserveRestoreJob(in)
	if err != nil {
		return nil, err
	}

	if fresh {
		if err := m.runRestore(ctx, &rec, &src, in.CopySourceTagsToTarget); err != nil {
			return nil, err
		}
	}

	return m.DescribeRestoreJob(ctx, rec.Job.RestoreJobID)
}

func (m *Mock) runRestore(ctx context.Context, rec *restoreJobRecord, src *pointRecord, copyTagsToTarget bool) error {
	req := &RestoreRequest{
		SnapshotArn: src.SnapshotArn, Metadata: copyTags(rec.Job.Metadata), Original: copyTags(src.Point.RestoreMetadata),
	}
	if copyTagsToTarget {
		req.Tags = copyTags(src.ResourceTags)
	}

	var (
		created string
		err     error
	)

	if backend := m.backends[rec.Job.ResourceType]; backend != nil {
		created, err = backend.Restore(ctx, req)
	} else {
		err = errors.Newf(errors.FailedPrecondition, "cloudemu does not emulate backups of %s resources", rec.Job.ResourceType)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if errors.IsInvalidArgument(err) {
		m.restoreJobs.Delete(rec.Job.RestoreJobID)

		return invalidParam("%s", errors.Message(err))
	}

	if err != nil {
		rec.Timeline.fail(errors.Message(err))
	} else {
		rec.Job.CreatedResourceArn = created
		rec.Timeline.succeed()
		m.points.Update(src.Point.RecoveryPointArn, func(p pointRecord) pointRecord {
			// A restore that began earlier can finish last.
			if t := p.Point.LastRestoreTime; t == nil || t.Before(rec.Timeline.DoneAt) {
				p.Point.LastRestoreTime = copyTime(&rec.Timeline.DoneAt)
			}

			return p
		})
	}

	m.restoreJobs.Set(rec.Job.RestoreJobID, *rec)

	return nil
}

// DescribeRestoreJob returns a job by id.
func (m *Mock) DescribeRestoreJob(ctx context.Context, id string) (*driver.RestoreJob, error) {
	m.sync(ctx)

	r, ok := m.restoreJobs.Get(id)
	if !ok {
		return nil, notFound("Restore job %s not found", id)
	}

	return r.view(m.now()), nil
}

// GetRestoreJobMetadata returns the metadata a job was started with.
func (m *Mock) GetRestoreJobMetadata(ctx context.Context, id string) (map[string]string, error) {
	j, err := m.DescribeRestoreJob(ctx, id)
	if err != nil {
		return nil, err
	}

	return j.Metadata, nil
}

// ListRestoreJobs returns a page of the restore jobs, newest first.
func (m *Mock) ListRestoreJobs(
	ctx context.Context, filter *driver.JobFilter, page driver.Page,
) (jobs []*driver.RestoreJob, nextToken string, err error) {
	filter = orEmpty(filter)

	if err := validateFilter(filter, restoreJobStates()); err != nil {
		return nil, "", err
	}

	m.sync(ctx)

	now := m.now()
	all := m.restoreJobs.SortedValues()
	out := make([]*driver.RestoreJob, 0, len(all))

	for i := range all {
		j := all[i].view(now)
		facts := jobFacts{
			state: j.Status, resourceArn: j.SourceResourceArn, resourceType: j.ResourceType,
			created: j.CreationDate, completed: j.CompletionDate,
		}

		if m.matchJob(filter, &facts) &&
			inRange(j.RecoveryPointCreationDate, filter.RecoveryPointCreatedAfter, filter.RecoveryPointCreatedBefore) {
			out = append(out, j)
		}
	}

	newestFirst(out, func(j *driver.RestoreJob) (time.Time, string) { return j.CreationDate, j.RestoreJobID })

	return pageOf(out, page)
}

// ListRestoreJobsByProtectedResource returns a page of the restore jobs of the
// resource named by filter.ResourceArn. A resource AWS Backup does not know is
// an error.
func (m *Mock) ListRestoreJobsByProtectedResource(
	ctx context.Context, filter *driver.JobFilter, page driver.Page,
) (jobs []*driver.RestoreJob, nextToken string, err error) {
	filter = orEmpty(filter)

	err = requireParams("ResourceArn", filter.ResourceArn)
	if err != nil {
		return nil, "", err
	}

	jobs, nextToken, err = m.ListRestoreJobs(ctx, filter, page)
	if err != nil || len(jobs) > 0 {
		return jobs, nextToken, err
	}

	if _, err = m.DescribeProtectedResource(ctx, filter.ResourceArn); err != nil {
		return nil, "", err
	}

	return jobs, nextToken, nil
}
