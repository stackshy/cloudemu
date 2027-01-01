package spanner

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// backupIDPattern is the documented backup id form, 2 to 60 characters.
var backupIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,58}[a-z0-9]$`)

const (
	minBackupLifetime = 6 * time.Hour
	maxBackupLifetime = 366 * 24 * time.Hour
)

func cloneBackup(in *spdriver.Backup) spdriver.Backup {
	b := *in
	b.DDL = slices.Clone(in.DDL)
	b.KMSKeyNames = slices.Clone(in.KMSKeyNames)

	return b
}

// checkNewBackup validates the id, parent instance and expiry of a backup about
// to be created. The caller holds the lock.
func (m *Mock) checkNewBackup(name string, expire time.Time) error {
	instance, id, ok := strings.Cut(name, "/backups/")
	if !ok || !backupIDPattern.MatchString(id) {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid backup id %q", id)
	}

	if !m.instances.Has(instance) {
		return notFound("instance", instance)
	}

	if m.backups.Has(name) {
		return cerrors.Newf(cerrors.AlreadyExists, "backup %q already exists", name)
	}

	return checkExpiry(expire, m.opts.Clock.Now())
}

func checkExpiry(expire, created time.Time) error {
	if expire.IsZero() {
		return cerrors.New(cerrors.InvalidArgument, "expire_time is required")
	}

	if d := expire.Sub(created); d < minBackupLifetime || d > maxBackupLifetime {
		return cerrors.New(cerrors.InvalidArgument, "expire_time must be between 6 hours and 366 days from the create time")
	}

	return nil
}

// recordBackup returns the backup b with the operation that made it.
func (m *Mock) recordBackup(b *spdriver.Backup, opType, source string) (*spdriver.Backup, *spdriver.Operation, error) {
	// The operation never reports the schema, so it does not keep a copy.
	snap := cloneBackup(b)
	snap.DDL = nil

	op, err := m.record(&spdriver.Operation{Type: opType, TargetName: b.Name, Backup: &snap, SourceBackup: source}, "")
	if err != nil {
		return nil, nil, err
	}

	return b, op, nil
}

// CreateBackup backs up a database of the same instance.
func (m *Mock) CreateBackup(_ context.Context, cfg *spdriver.CreateBackupConfig) (*spdriver.Backup, *spdriver.Operation, error) {
	b, err := m.addBackup(cfg)
	if err != nil {
		return nil, nil, err
	}

	return m.recordBackup(b, spdriver.OpCreateBackup, "")
}

// addBackup saves the backup of cfg and returns a copy.
func (m *Mock) addBackup(cfg *spdriver.CreateBackupConfig) (*spdriver.Backup, error) {
	instance, _, _ := strings.Cut(cfg.Name, "/backups/")
	database := cfg.Database

	if !strings.HasPrefix(database, instance+"/databases/") {
		database = scope.ByProjectID(database, m.projectID)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkNewBackup(cfg.Name, cfg.ExpireTime); err != nil {
		return nil, err
	}

	if !strings.HasPrefix(database, instance+"/databases/") {
		return nil, cerrors.New(cerrors.InvalidArgument, "database must be in the same instance as the backup")
	}

	db, ok := m.databases.Get(database)
	if !ok {
		return nil, notFound("database", database)
	}

	now := m.opts.Clock.Now().UTC()

	version := cfg.VersionTime.UTC()
	if cfg.VersionTime.IsZero() {
		version = now
	} else if version.After(now) || version.Before(m.view(&db).EarliestVersionTime) {
		return nil, cerrors.New(cerrors.InvalidArgument, "version_time is outside the database's version retention period")
	}

	b := spdriver.Backup{
		Name: cfg.Name, Database: database, DatabaseDialect: db.DatabaseDialect, State: spdriver.StateReady,
		CreateTime: now, VersionTime: version, ExpireTime: cfg.ExpireTime.UTC(), MaxExpireTime: now.Add(maxBackupLifetime),
		DDL: slices.Clone(db.DDL), DefaultLeader: db.DefaultLeader, Retention: db.VersionRetentionPeriod,
		KMSKeyName: db.KMSKeyName, KMSKeyNames: slices.Clone(db.KMSKeyNames),
	}

	m.backups.Set(b.Name, b)

	out := cloneBackup(&b)

	return &out, nil
}

// CopyBackup copies a backup into an instance.
func (m *Mock) CopyBackup(_ context.Context, cfg spdriver.CopyBackupConfig) (*spdriver.Backup, *spdriver.Operation, error) {
	b, err := m.addBackupCopy(&cfg)
	if err != nil {
		return nil, nil, err
	}

	return m.recordBackup(b, spdriver.OpCopyBackup, cfg.SourceBackup)
}

// backupNamed finds the backup a request refers to by the name it sent, or by
// byID, the same name with the project's ID in place of its number.
func (m *Mock) backupNamed(name, byID string) (spdriver.Backup, bool) {
	if b, ok := m.backups.Get(name); ok {
		return b, true
	}

	return m.backups.Get(byID)
}

// addBackupCopy saves the copy cfg asks for and returns a copy of it.
func (m *Mock) addBackupCopy(cfg *spdriver.CopyBackupConfig) (*spdriver.Backup, error) {
	sourceByID := scope.ByProjectID(cfg.SourceBackup, m.projectID)

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkNewBackup(cfg.Name, cfg.ExpireTime); err != nil {
		return nil, err
	}

	source, ok := m.backupNamed(cfg.SourceBackup, sourceByID)
	if !ok {
		return nil, notFound("backup", cfg.SourceBackup)
	}

	// A copy cannot outlive what its source was allowed.
	if !source.MaxExpireTime.IsZero() && cfg.ExpireTime.After(source.MaxExpireTime) {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"expire_time must be at most 366 days from the create time of the source backup")
	}

	b := cloneBackup(&source)
	b.Name = cfg.Name
	b.CreateTime = m.opts.Clock.Now().UTC()
	b.ExpireTime = cfg.ExpireTime.UTC()

	m.backups.Set(b.Name, b)

	out := cloneBackup(&b)

	return &out, nil
}

// GetBackup returns a backup by full name.
func (m *Mock) GetBackup(_ context.Context, name string) (*spdriver.Backup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	b, ok := m.backups.Get(name)
	if !ok {
		return nil, notFound("backup", name)
	}

	out := cloneBackup(&b)

	return &out, nil
}

// ListBackups returns every backup under an instance.
func (m *Mock) ListBackups(_ context.Context, parent string) ([]spdriver.Backup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.instances.Has(parent) {
		return nil, notFound("instance", parent)
	}

	all := m.backups.SortedValues()
	out := make([]spdriver.Backup, 0, len(all))

	for i := range all {
		if strings.HasPrefix(all[i].Name, parent+"/backups/") {
			out = append(out, cloneBackup(&all[i]))
		}
	}

	return out, nil
}

// UpdateBackupExpireTime moves a backup's expiration, still measured from its
// create time.
func (m *Mock) UpdateBackupExpireTime(_ context.Context, name string, expire time.Time) (*spdriver.Backup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	b, ok := m.backups.Get(name)
	if !ok {
		return nil, notFound("backup", name)
	}

	if err := checkExpiry(expire, b.CreateTime); err != nil {
		return nil, err
	}

	if !b.MaxExpireTime.IsZero() && expire.After(b.MaxExpireTime) {
		return nil, cerrors.New(cerrors.InvalidArgument, "expire_time must not exceed the backup's max_expire_time")
	}

	b.ExpireTime = expire.UTC()
	m.backups.Set(name, b)

	out := cloneBackup(&b)

	return &out, nil
}

// DeleteBackup deletes a backup.
func (m *Mock) DeleteBackup(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.backups.Delete(name) {
		return notFound("backup", name)
	}

	return nil
}

// checkRestoreTarget enforces that a restore stays in the backup's project and
// lands on an instance with the same instance configuration. The caller holds
// the lock.
func (m *Mock) checkRestoreTarget(instance, backup string) error {
	source, _, _ := strings.Cut(backup, "/backups/")
	project, _, _ := strings.Cut(source, "/instances/")

	if !strings.HasPrefix(instance, project+"/instances/") {
		return cerrors.New(cerrors.InvalidArgument, "a database can only be restored in the project of its backup")
	}

	from, ok := m.instances.Get(source)
	if !ok {
		return notFound("instance", source)
	}

	to, ok := m.instances.Get(instance)
	if ok && to.Config == from.Config {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"the target instance must use the backup's instance configuration %q", from.Config)
}

// RestoreDatabase creates the database name from a backup.
func (m *Mock) RestoreDatabase(_ context.Context, name, backup string) (*spdriver.Database, *spdriver.Operation, error) {
	if lastSegment(name) == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "databaseId is required")
	}

	if err := checkDatabaseID(name); err != nil {
		return nil, nil, err
	}

	db, err := m.addRestored(name, backup)
	if err != nil {
		return nil, nil, err
	}

	op, err := m.record(&spdriver.Operation{Type: spdriver.OpRestoreDatabase, TargetName: name, Database: m.opView(db)}, "")
	if err != nil {
		return nil, nil, err
	}

	return db, op, nil
}

// addRestored saves the database name with the content of backup.
func (m *Mock) addRestored(name, backup string) (*spdriver.Database, error) {
	backupByID := scope.ByProjectID(backup, m.projectID)

	m.mu.Lock()
	defer m.mu.Unlock()

	instance, _, _ := strings.Cut(name, "/databases/")
	if err := m.checkNewDatabase(instance, name); err != nil {
		return nil, err
	}

	b, ok := m.backupNamed(backup, backupByID)
	if !ok {
		return nil, notFound("backup", backup)
	}

	if err := m.checkRestoreTarget(instance, b.Name); err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()
	db := spdriver.Database{
		Name: name, State: spdriver.StateReady, DatabaseDialect: b.DatabaseDialect, CreateTime: now,
		VersionRetentionPeriod: b.Retention, DefaultLeader: b.DefaultLeader, DDL: slices.Clone(b.DDL),
		KMSKeyName: b.KMSKeyName, KMSKeyNames: slices.Clone(b.KMSKeyNames),
		RestoreInfo: &spdriver.RestoreInfo{
			Backup: b.Name, SourceDatabase: b.Database, VersionTime: b.VersionTime, CreateTime: b.CreateTime,
		},
	}
	m.databases.Set(name, db)

	return m.view(&db), nil
}
