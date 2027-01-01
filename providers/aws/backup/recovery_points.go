package backup

import (
	"context"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

const day = hoursPerDay * time.Hour

// pointRecord is one stored recovery point.
type pointRecord struct {
	Point driver.RecoveryPoint `json:"point"`
	// SnapshotArn is the backend's snapshot, empty when it has none.
	SnapshotArn string `json:"snapshotArn,omitempty"`
	Managed     bool   `json:"managed,omitempty"`
	// ResourceTags are the source's tags when it was backed up.
	ResourceTags map[string]string `json:"resourceTags,omitempty"`
	// LastStatus and ColdPublished track what was published.
	LastStatus    string `json:"lastStatus,omitempty"`
	ColdPublished bool   `json:"coldPublished,omitempty"`
	// Deleting is set while the snapshot is being deleted, so that nothing
	// changes the recovery point in the meantime.
	Deleting bool `json:"deleting,omitempty"`
	// Abandoned marks the partial backup of a stopped job.
	Abandoned bool `json:"abandoned,omitempty"`
}

func (m *Mock) recoveryPointARN() string {
	return m.arn(kindRecoveryPoint, idgen.UUID())
}

// placeIn puts the recovery point into a vault. A fully managed one is encrypted
// with the vault's key, any other keeps the encryption of its source.
func (r *pointRecord) placeIn(v *driver.Vault, encrypted bool, key string) {
	r.Point.BackupVaultName = v.Name
	r.Point.BackupVaultArn = v.Arn
	r.Point.IsEncrypted = encrypted
	r.Point.EncryptionKeyArn = key

	if r.Managed {
		r.Point.IsEncrypted = true
		r.Point.EncryptionKeyArn = v.EncryptionKeyArn
	}
}

// lifecycleDates returns when the recovery point moves to cold storage and when
// it is deleted.
func (r *pointRecord) lifecycleDates() (cold, del *time.Time) {
	lc := r.Point.Lifecycle
	if lc == nil {
		return nil, nil
	}

	if lc.MoveToColdStorageAfterDays != nil && supportsCold(r.Point.ResourceType, r.Managed, lc) {
		t := r.Point.CreationDate.Add(time.Duration(*lc.MoveToColdStorageAfterDays) * day)
		cold = &t
	}

	if lc.DeleteAfterDays != nil {
		t := r.Point.CreationDate.Add(time.Duration(*lc.DeleteAfterDays) * day)
		del = &t
	}

	return cold, del
}

// view renders the recovery point as it stands at now.
func (r *pointRecord) view(now time.Time) *driver.RecoveryPoint {
	p := r.Point
	p.Lifecycle = copyLifecycle(r.Point.Lifecycle)
	p.Tags = copyTags(r.Point.Tags)
	p.RestoreMetadata = copyTags(r.Point.RestoreMetadata)
	p.LastRestoreTime = nil
	p.StorageClass = driver.StorageClassWarm
	p.MoveToColdStorageAt, p.DeleteAt = r.lifecycleDates()

	if t := r.Point.LastRestoreTime; t != nil && !now.Before(*t) {
		p.LastRestoreTime = copyTime(t)
	}

	if p.MoveToColdStorageAt != nil && !now.Before(*p.MoveToColdStorageAt) {
		p.StorageClass = driver.StorageClassCold
	}

	switch {
	case r.Deleting:
		p.Status = driver.RecoveryPointDeleting
	case r.Abandoned:
		p.Status = driver.RecoveryPointExpired
	case now.Before(p.CompletionDate):
		p.Status = driver.RecoveryPointCreating
	case p.DeleteAt != nil && !now.Before(*p.DeleteAt):
		p.Status = driver.RecoveryPointExpired
	default:
		p.Status = driver.RecoveryPointCompleted
	}

	return &p
}

// pointCounts counts the recovery points of every vault.
func (m *Mock) pointCounts() map[string]int64 {
	out := map[string]int64{}

	all := m.points.SortedValues()
	for i := range all {
		out[all[i].Point.BackupVaultName]++
	}

	return out
}

// discard deletes a backend snapshot. One that is already gone is fine.
func (m *Mock) discard(ctx context.Context, resourceType, snapshotArn string) error {
	backend := m.backends[resourceType]
	if backend == nil || snapshotArn == "" {
		return nil
	}

	if err := backend.Discard(ctx, snapshotArn); err != nil && !errors.IsNotFound(err) {
		return err
	}

	return nil
}

func (m *Mock) getPoint(vaultName, arn string) (pointRecord, error) {
	if !m.vaults.Has(vaultName) {
		return pointRecord{}, notFound("Backup vault %s not found", vaultName)
	}

	r, ok := m.points.Get(arn)
	if !ok || r.Point.BackupVaultName != vaultName {
		return pointRecord{}, notFound("Recovery point %s not found in backup vault %s", arn, vaultName)
	}

	return r, nil
}

// DescribeRecoveryPoint returns a recovery point of a vault.
func (m *Mock) DescribeRecoveryPoint(ctx context.Context, vaultName, recoveryPointArn string) (*driver.RecoveryPoint, error) {
	m.sync(ctx)

	r, err := m.getPoint(vaultName, recoveryPointArn)
	if err != nil {
		return nil, err
	}

	return r.view(m.now()), nil
}

// GetRecoveryPointRestoreMetadata returns a recovery point with the metadata
// that describes its source.
func (m *Mock) GetRecoveryPointRestoreMetadata(ctx context.Context, vaultName, recoveryPointArn string) (*driver.RecoveryPoint, error) {
	return m.DescribeRecoveryPoint(ctx, vaultName, recoveryPointArn)
}

// checkDeletable rejects deleting a recovery point that is still being written,
// is in a locked vault or is under a legal hold. Any Vault Lock counts, whatever
// its mode and grace time, but an EXPIRED recovery point can still be deleted.
func (m *Mock) checkDeletable(r *pointRecord) error {
	p := r.view(m.now())

	if p.Status == driver.RecoveryPointCreating || p.Status == driver.RecoveryPointDeleting {
		return invalidState("Recovery point %s is in status %s and cannot be deleted", p.RecoveryPointArn, p.Status)
	}

	if v, ok := m.vaults.Get(p.BackupVaultName); ok && v.Locked && p.Status != driver.RecoveryPointExpired {
		return invalidRequest("Recovery point %s cannot be deleted: backup vault %s is locked", p.RecoveryPointArn, v.Name)
	}

	if m.held(&r.Point) {
		return invalidRequest("Recovery point %s cannot be deleted: it is under a legal hold", p.RecoveryPointArn)
	}

	return nil
}

// beginDelete marks a recovery point as being deleted, if it can be. It returns
// the recovery point as it was before.
func (m *Mock) beginDelete(vaultName, arn string) (pointRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, err := m.getPoint(vaultName, arn)
	if err != nil {
		return r, err
	}

	if err := m.checkDeletable(&r); err != nil {
		return r, err
	}

	m.markDeleting(&r)

	return r, nil
}

// markDeleting stores that r is being deleted. The caller holds m.mu.
func (m *Mock) markDeleting(r *pointRecord) {
	marked := *r
	marked.Deleting = true
	m.points.Set(r.Point.RecoveryPointArn, marked)
}

// finishDelete deletes the snapshot behind a marked recovery point and then the
// recovery point. When the snapshot cannot be deleted the recovery point stays.
func (m *Mock) finishDelete(ctx context.Context, r *pointRecord) error {
	err := m.discard(ctx, r.Point.ResourceType, r.SnapshotArn)

	m.mu.Lock()
	defer m.mu.Unlock()

	if err == nil {
		m.points.Delete(r.Point.RecoveryPointArn)

		return nil
	}

	m.points.Update(r.Point.RecoveryPointArn, func(p pointRecord) pointRecord {
		p.Deleting = false

		return p
	})

	return err
}

// DeleteRecoveryPoint deletes a recovery point and the snapshot behind it.
func (m *Mock) DeleteRecoveryPoint(ctx context.Context, vaultName, recoveryPointArn string) error {
	m.sync(ctx)

	r, err := m.beginDelete(vaultName, recoveryPointArn)
	if err != nil {
		return err
	}

	if err := m.finishDelete(ctx, &r); err != nil {
		return invalidRequest("Recovery point %s cannot be deleted: %s", recoveryPointArn, errors.Message(err))
	}

	m.publish(ctx, []notice{pointNotice(&r, m.now(), driver.RecoveryPointDeleting)})

	return nil
}

// mergeLifecycle applies an update: a nil member keeps the current value and -1
// removes it.
func mergeLifecycle(current, update *driver.Lifecycle) *driver.Lifecycle {
	out := copyLifecycle(current)
	if out == nil {
		out = &driver.Lifecycle{}
	}

	apply := func(dst **int64, src *int64) {
		switch {
		case src == nil:
		case *src == removeLifecycle:
			*dst = nil
		default:
			*dst = copyInt64(src)
		}
	}

	apply(&out.MoveToColdStorageAfterDays, update.MoveToColdStorageAfterDays)
	apply(&out.DeleteAfterDays, update.DeleteAfterDays)

	if update.OptInToArchiveForSupportedResources != nil {
		out.OptInToArchiveForSupportedResources = copyBool(update.OptInToArchiveForSupportedResources)
	}

	return out
}

// newLifecycle is the lifecycle of a new recovery point. A -1 keeps it
// indefinitely, like an absent member.
func newLifecycle(in *driver.Lifecycle) *driver.Lifecycle {
	if in == nil {
		return nil
	}

	return mergeLifecycle(nil, in)
}

// UpdateRecoveryPointLifecycle changes when a recovery point moves to cold
// storage and when it is deleted.
func (m *Mock) UpdateRecoveryPointLifecycle(
	ctx context.Context, vaultName, recoveryPointArn string, lifecycle *driver.Lifecycle,
) (*driver.RecoveryPoint, error) {
	m.sync(ctx)

	m.mu.Lock()
	defer m.mu.Unlock()

	r, err := m.getPoint(vaultName, recoveryPointArn)
	if err != nil {
		return nil, err
	}

	if r.Deleting {
		return nil, invalidState("Recovery point %s is being deleted", recoveryPointArn)
	}

	if lifecycle == nil {
		lifecycle = &driver.Lifecycle{}
	}

	if err := validateLifecycle(lifecycle); err != nil {
		return nil, err
	}

	next := mergeLifecycle(r.Point.Lifecycle, lifecycle)
	if err := validateLifecycle(next); err != nil {
		return nil, err
	}

	if v, _ := m.vaults.Get(vaultName); v.Locked {
		return nil, invalidRequest("The lifecycle of recovery point %s cannot be changed: backup vault %s is locked", recoveryPointArn, vaultName)
	}

	if r.view(m.now()).StorageClass == driver.StorageClassCold && lifecycle.MoveToColdStorageAfterDays != nil {
		return nil, invalidRequest("MoveToColdStorageAfterDays cannot be changed after a backup has moved to cold storage")
	}

	r.Point.Lifecycle = next
	m.points.Set(recoveryPointArn, r)

	return r.view(m.now()), nil
}

// listPoints returns the recovery points keep accepts, newest first.
func (m *Mock) listPoints(keep func(*driver.RecoveryPoint) bool) []*driver.RecoveryPoint {
	now := m.now()
	all := m.points.SortedValues()
	out := make([]*driver.RecoveryPoint, 0, len(all))

	for i := range all {
		if p := all[i].view(now); keep(p) {
			out = append(out, p)
		}
	}

	newestFirst(out, func(p *driver.RecoveryPoint) (time.Time, string) { return p.CreationDate, p.RecoveryPointArn })

	return out
}

// ListRecoveryPointsByBackupVault returns a page of a vault's recovery points.
func (m *Mock) ListRecoveryPointsByBackupVault(
	ctx context.Context, vaultName string, f *driver.RecoveryPointFilter, page driver.Page,
) (points []*driver.RecoveryPoint, nextToken string, err error) {
	f = orEmpty(f)

	m.sync(ctx)

	if !m.vaults.Has(vaultName) || !matches(f.VaultAccountID, m.opts.AccountID) {
		return nil, "", notFound("Backup vault %s not found", vaultName)
	}

	// No recovery point comes from a backup plan or a composite backup.
	none := f.BackupPlanID != "" || f.ParentArn != ""

	return pageOf(m.listPoints(func(p *driver.RecoveryPoint) bool {
		return !none && p.BackupVaultName == vaultName && matches(f.ResourceArn, p.ResourceArn) &&
			matches(f.ResourceType, p.ResourceType) && inRange(p.CreationDate, f.CreatedAfter, f.CreatedBefore)
	}), page)
}

// ListRecoveryPointsByResource returns a page of a resource's recovery points.
func (m *Mock) ListRecoveryPointsByResource(
	ctx context.Context, resourceArn string, page driver.Page,
) (points []*driver.RecoveryPoint, nextToken string, err error) {
	m.sync(ctx)

	return pageOf(m.listPoints(func(p *driver.RecoveryPoint) bool { return p.ResourceArn == resourceArn }), page)
}

// GetSupportedResourceTypes lists the resource types AWS Backup supports.
func (*Mock) GetSupportedResourceTypes(_ context.Context) ([]string, error) {
	out := supportedTypes()
	sort.Strings(out)

	return out, nil
}

// protectedResources groups the completed recovery points of one vault, or of
// every vault when vaultName is empty, by resource.
func (m *Mock) protectedResources(vaultName string) []*driver.ProtectedResource {
	byArn := map[string]*driver.ProtectedResource{}

	points := m.listPoints(func(p *driver.RecoveryPoint) bool {
		return p.Status != driver.RecoveryPointCreating && matches(vaultName, p.BackupVaultName)
	})

	// listPoints orders newest first, so the first one seen is the latest.
	for _, p := range points {
		if byArn[p.ResourceArn] == nil {
			byArn[p.ResourceArn] = &driver.ProtectedResource{
				ResourceArn: p.ResourceArn, ResourceType: p.ResourceType, ResourceName: p.ResourceName,
				LastBackupTime: p.CreationDate, LastBackupVaultArn: p.BackupVaultArn, LastRecoveryPointArn: p.RecoveryPointArn,
			}
		}
	}

	out := make([]*driver.ProtectedResource, 0, len(byArn))
	for _, r := range byArn {
		out = append(out, r)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ResourceArn < out[j].ResourceArn })

	return out
}

// ListProtectedResources returns a page of the resources that have been backed up.
func (m *Mock) ListProtectedResources(
	ctx context.Context, page driver.Page,
) (resources []*driver.ProtectedResource, nextToken string, err error) {
	m.sync(ctx)

	return pageOf(m.protectedResources(""), page)
}

// ListProtectedResourcesByBackupVault returns a page of the resources that have
// a recovery point in a vault.
func (m *Mock) ListProtectedResourcesByBackupVault(
	ctx context.Context, vaultName string, page driver.Page,
) (resources []*driver.ProtectedResource, nextToken string, err error) {
	m.sync(ctx)

	if !m.vaults.Has(vaultName) {
		return nil, "", notFound("Backup vault %s not found", vaultName)
	}

	return pageOf(m.protectedResources(vaultName), page)
}

// DescribeProtectedResource returns a backed-up resource and its latest restore.
func (m *Mock) DescribeProtectedResource(ctx context.Context, resourceArn string) (*driver.ProtectedResource, error) {
	m.sync(ctx)

	for _, r := range m.protectedResources("") {
		if r.ResourceArn != resourceArn {
			continue
		}

		m.addLatestRestore(r)

		return r, nil
	}

	return nil, notFound("Resource %s is not protected by AWS Backup", resourceArn)
}

// addLatestRestore fills in the resource's most recent completed restore.
func (m *Mock) addLatestRestore(r *driver.ProtectedResource) {
	now := m.now()
	all := m.restoreJobs.SortedValues()

	for i := range all {
		j := all[i].view(now)
		if j.SourceResourceArn != r.ResourceArn || j.Status != driver.StateCompleted ||
			j.CreationDate.Before(r.LatestRestoreJobCreationDate) {
			continue
		}

		minutes := int64(j.CompletionDate.Sub(j.CreationDate) / time.Minute)
		r.LatestRestoreJobCreationDate = j.CreationDate
		r.LatestRestoreRecoveryPointCreationDate = j.RecoveryPointCreationDate
		r.LatestRestoreExecutionTimeMinutes = &minutes
	}
}
