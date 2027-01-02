// Package backupdr provides an in-memory mock of the Google Cloud Backup and DR
// control plane (backupdr.googleapis.com/v1). It models backup vaults and the
// long-running operations their mutating RPCs return. It is control-plane only:
// there are no data sources, backups, backup plans or restores, so every vault
// is empty (backupCount 0) unless its state is restored from a snapshot that
// says otherwise.
package backupdr

import (
	"context"
	"maps"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	bdrdriver "github.com/stackshy/cloudemu/v2/services/backupdr/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

var _ bdrdriver.BackupDR = (*Mock)(nil)

const (
	vaultsColl = "backupVaults"

	// anyLocation is the list wildcard real Backup and DR accepts in place of a
	// location ("projects/p/locations/-") to list across every location.
	anyLocation = "-"

	opCreate = "create"
	opUpdate = "update"
	opDelete = "delete"
)

// Mock is the in-memory Backup and DR control-plane implementation. Each vault
// is keyed by its full GCP resource name.
type Mock struct {
	mu sync.RWMutex

	requestIDs idempotency.Keys // orders the writes with the same request id

	vaults    *memstore.Store[bdrdriver.BackupVault]
	completed *memstore.Store[savedRequest]

	opts *config.Options
	// ops holds the operations the mutating calls return.
	ops opdriver.Store

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new Backup and DR mock.
// The operations it returns are recorded in ops and read back from it.
func New(opts *config.Options, ops opdriver.Store) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:    writes,
		vaults:    memstore.New[bdrdriver.BackupVault](counted),
		completed: memstore.New[savedRequest](counted),
		opts:      opts,
		ops:       ops,
	}
}

// resourceName builds the full backup vault resource name.
func resourceName(project, location, id string) string {
	return "projects/" + project + "/locations/" + location + "/" + vaultsColl + "/" + id
}

// newOp records the completed operation that did opType on target and returns
// it. res is the vault as the call left it, nil after a delete. A validateOnly
// call changed nothing, so its operation has no name and no record. The caller
// holds the write lock.
func (m *Mock) newOp(
	project, location, opType, target string, res *bdrdriver.BackupVault, validateOnly bool,
) (*bdrdriver.Operation, error) {
	if validateOnly {
		return &bdrdriver.Operation{Done: true, TargetName: target, Type: opType}, nil
	}

	rec, err := operations.RecordResult(m.ops,
		operations.LocationStart(m.opts.Clock, bdrdriver.OperationService, project, location, opType, target), res)
	if err != nil {
		return nil, err
	}

	return toOperation(&rec), nil
}

// toOperation is a record in the driver's shape.
func toOperation(rec *opdriver.Operation) *bdrdriver.Operation {
	return &bdrdriver.Operation{Name: rec.Name, Done: rec.Done, TargetName: rec.Target, Type: rec.Type, CreateTime: rec.Created}
}

// CreateBackupVault validates the request, mints the output-only fields (state
// ACTIVE, deterministic serviceAccount, uid, etag, zero usage, timestamps) and
// returns the completed LRO. With ValidateOnly nothing is stored.
func (m *Mock) CreateBackupVault(ctx context.Context, cfg *bdrdriver.BackupVaultConfig) (
	*bdrdriver.BackupVault, *bdrdriver.Operation, error,
) {
	return m.mutate(ctx, cfg, opCreate, nil)
}

func (m *Mock) create(cfg *bdrdriver.BackupVaultConfig) (*bdrdriver.BackupVault, error) {
	if err := validateCreate(cfg); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(cfg.Project, cfg.Location, cfg.ID)
	if m.vaults.Has(key) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "backup vault %q already exists", key)
	}

	now := m.opts.Clock.Now().UTC()
	v := bdrdriver.BackupVault{
		Project:                                cfg.Project,
		Location:                               cfg.Location,
		ID:                                     cfg.ID,
		Description:                            cfg.Description,
		Labels:                                 maps.Clone(cfg.Labels),
		Annotations:                            maps.Clone(cfg.Annotations),
		BackupMinimumEnforcedRetentionDuration: cfg.BackupMinimumEnforcedRetentionDuration,
		BackupRetentionInheritance:             inheritance(cfg.BackupRetentionInheritance),
		EffectiveTime:                          effectiveTime(cfg.EffectiveTime),
		AccessRestriction:                      defaultAccessRestriction(cfg.AccessRestriction),
		EncryptionConfig:                       cfg.EncryptionConfig.Clone(),
		State:                                  stateActive,
		ServiceAccount:                         serviceAccount(cfg.Project),
		UID:                                    idgen.UUID(),
		Revision:                               1,
		CreateTime:                             now,
		UpdateTime:                             now,
	}
	v.Etag = etagFor(&v)

	if !cfg.ValidateOnly {
		m.vaults.Set(key, v)
	}

	out := v.Clone()

	return &out, nil
}

// GetBackupVault returns a vault by identity, cloned.
func (m *Mock) GetBackupVault(_ context.Context, project, location, id string) (*bdrdriver.BackupVault, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	v, ok := m.vaults.Get(resourceName(project, location, id))
	if !ok {
		return nil, notFoundErr(project, location, id)
	}

	out := v.Clone()

	return &out, nil
}

// ListBackupVaults returns every vault in a project+location (or every location
// for "-"), ordered by resource name.
func (m *Mock) ListBackupVaults(_ context.Context, project, location string) ([]bdrdriver.BackupVault, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.vaults.SortedValues()
	out := make([]bdrdriver.BackupVault, 0, len(all))

	for i := range all {
		if all[i].Project != project || (location != anyLocation && all[i].Location != location) {
			continue
		}

		out = append(out, all[i].Clone())
	}

	return out, nil
}

// UpdateBackupVault applies a field-masked update. The mask is required and may
// only name mutable fields; a supplied etag must match. Every successful update
// bumps the revision, rotates the etag and advances updateTime. With
// ValidateOnly nothing is stored.
func (m *Mock) UpdateBackupVault(ctx context.Context, cfg *bdrdriver.BackupVaultConfig, mask []string) (
	*bdrdriver.BackupVault, *bdrdriver.Operation, error,
) {
	return m.mutate(ctx, cfg, opUpdate, mask)
}

func (m *Mock) update(cfg *bdrdriver.BackupVaultConfig, mask []string) (*bdrdriver.BackupVault, error) {
	fields, err := normalizeMask(mask)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(cfg.Project, cfg.Location, cfg.ID)

	v, ok := m.vaults.Get(key)
	if !ok {
		return nil, notFoundErr(cfg.Project, cfg.Location, cfg.ID)
	}

	if cfg.Etag != "" && cfg.Etag != v.Etag {
		return nil, staleEtagErr(key)
	}

	now := m.opts.Clock.Now().UTC()

	if err := applyMask(&v, cfg, fields, now); err != nil {
		return nil, err
	}

	v.Revision++
	v.UpdateTime = now
	v.Etag = etagFor(&v)

	if !cfg.ValidateOnly {
		m.vaults.Set(key, v)
	}

	out := v.Clone()

	return &out, nil
}

// staleEtagErr is ErrEtagMismatch for the vault key.
func staleEtagErr(key string) error {
	return cerrors.NewReasonf(cerrors.Aborted, bdrdriver.ErrEtagMismatch.Reason,
		"backup vault %q: %s", key, bdrdriver.ErrEtagMismatch.Message)
}

// DeleteBackupVault removes a vault and returns the completed LRO. An absent
// vault is NOT_FOUND unless AllowMissing; a stale etag is rejected; a vault that
// still holds backups is FAILED_PRECONDITION unless Force.
func (m *Mock) DeleteBackupVault(ctx context.Context, req *bdrdriver.DeleteBackupVaultRequest) (
	*bdrdriver.Operation, error,
) {
	key := resourceName(req.Project, req.Location, req.ID)
	out := m.once(ctx, req.RequestID, opDelete, key, req.ValidateOnly, func() result {
		if err := m.remove(req); err != nil {
			return result{err: err}
		}

		op, err := m.newOp(req.Project, req.Location, opDelete, key, nil, req.ValidateOnly)

		return result{op: op, err: err}
	})

	return out.op, out.err
}

func (m *Mock) remove(req *bdrdriver.DeleteBackupVaultRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(req.Project, req.Location, req.ID)

	v, ok := m.vaults.Get(key)
	if !ok {
		if req.AllowMissing {
			return nil
		}

		return notFoundErr(req.Project, req.Location, req.ID)
	}

	if req.Etag != "" && req.Etag != v.Etag {
		return staleEtagErr(key)
	}

	if !v.Deletable() && !req.Force {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"backup vault %q contains %d backups; set force=true to delete it with its data sources", key, v.BackupCount)
	}

	if !req.ValidateOnly {
		m.vaults.Delete(key)
	}

	return nil
}

// GetOperation returns an operation of this service by name, or a NotFound
// error.
func (m *Mock) GetOperation(ctx context.Context, name string) (*bdrdriver.Operation, error) {
	rec, err := operations.Owned(ctx, m.ops, bdrdriver.OperationService, name)
	if err != nil {
		return nil, err
	}

	return toOperation(rec), nil
}

// notFoundErr builds the NOT_FOUND error carrying the full resource name.
func notFoundErr(project, location, id string) error {
	return cerrors.Newf(cerrors.NotFound, "backup vault %q not found", resourceName(project, location, id))
}
