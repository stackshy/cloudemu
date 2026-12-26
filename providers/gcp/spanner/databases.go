package spanner

import (
	"context"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// operationIDPattern is the form a caller-supplied updateDdl operation id takes.
var operationIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func cloneDatabase(in *spdriver.Database) spdriver.Database {
	d := *in
	d.DDL = slices.Clone(in.DDL)
	d.KMSKeyNames = slices.Clone(in.KMSKeyNames)

	if in.RestoreInfo != nil {
		info := *in.RestoreInfo
		d.RestoreInfo = &info
	}

	return d
}

// view is the copy a caller sees, with the earliest readable version filled in
// from the retention period.
func (m *Mock) view(in *spdriver.Database) *spdriver.Database {
	d := cloneDatabase(in)

	retention, err := parseRetention(d.VersionRetentionPeriod)
	if err != nil {
		return &d
	}

	d.EarliestVersionTime = m.opts.Clock.Now().UTC().Add(-retention)
	if d.EarliestVersionTime.Before(d.CreateTime) {
		d.EarliestVersionTime = d.CreateTime
	}

	return &d
}

// opView is the copy an operation keeps: it never reports the schema.
func (m *Mock) opView(in *spdriver.Database) *spdriver.Database {
	d := m.view(in)
	d.DDL = nil

	return d
}

// checkNewDatabase verifies that name is free under an existing instance. The
// caller holds the lock.
func (m *Mock) checkNewDatabase(instance, name string) error {
	if !m.instances.Has(instance) {
		return notFound("instance", instance)
	}

	if m.databases.Has(name) {
		return cerrors.Newf(cerrors.AlreadyExists, "database %q already exists", name)
	}

	return nil
}

// CreateDatabase creates a database under an existing instance, ready
// immediately. The initial DDL is the request's extra statements, applied
// atomically with the create.
func (m *Mock) CreateDatabase(_ context.Context, cfg spdriver.CreateDatabaseConfig) (*spdriver.Database, *spdriver.Operation, error) {
	if err := checkDatabaseID(cfg.Name); err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.checkNewDatabase(cfg.Parent, cfg.Name); err != nil {
		return nil, nil, err
	}

	db := spdriver.Database{
		Name:                   cfg.Name,
		State:                  spdriver.StateReady,
		DatabaseDialect:        orDefault(cfg.DatabaseDialect, spdriver.DialectGoogleStandardSQL),
		VersionRetentionPeriod: spdriver.DefaultVersionRetentionPeriod,
		CreateTime:             m.opts.Clock.Now().UTC(),
		KMSKeyName:             cfg.KMSKeyName,
		KMSKeyNames:            slices.Clone(cfg.KMSKeyNames),
	}
	if err := applyDDL(&db, cfg.ExtraStatements); err != nil {
		return nil, nil, err
	}

	m.databases.Set(cfg.Name, db)

	op, err := m.record(&spdriver.Operation{Type: spdriver.OpCreateDatabase, TargetName: cfg.Name, Database: m.opView(&db)}, "")
	if err != nil {
		return nil, nil, err
	}

	return m.view(&db), op, nil
}

// GetDatabase returns a database by full name.
func (m *Mock) GetDatabase(_ context.Context, name string) (*spdriver.Database, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	db, ok := m.databases.Get(name)
	if !ok {
		return nil, notFound("database", name)
	}

	return m.view(&db), nil
}

// ListDatabases returns every database under an instance (parent).
func (m *Mock) ListDatabases(_ context.Context, parent string) ([]spdriver.Database, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.instances.Has(parent) {
		return nil, notFound("instance", parent)
	}

	prefix := parent + "/databases/"
	all := m.databases.SortedValues()
	out := make([]spdriver.Database, 0, len(all))

	for i := range all {
		if strings.HasPrefix(all[i].Name, prefix) {
			out = append(out, *m.view(&all[i]))
		}
	}

	return out, nil
}

// UpdateDatabase changes enable_drop_protection, the only field real Spanner
// lets this call change.
func (m *Mock) UpdateDatabase(
	_ context.Context, name string, cfg spdriver.UpdateDatabaseConfig,
) (*spdriver.Database, *spdriver.Operation, error) {
	if len(cfg.FieldMask) == 0 {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "update_mask is required")
	}

	for _, f := range cfg.FieldMask {
		if f != "enabledropprotection" {
			return nil, nil, cerrors.New(cerrors.InvalidArgument, "only enable_drop_protection can be updated")
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	db, ok := m.databases.Get(name)
	if !ok {
		return nil, nil, notFound("database", name)
	}

	db.EnableDropProtection = cfg.EnableDropProtection
	m.databases.Set(name, db)

	op, err := m.record(&spdriver.Operation{
		Type: spdriver.OpUpdateDatabase, TargetName: name,
		Database: m.opView(&db), UpdateMask: []string{"enable_drop_protection"},
	}, "")
	if err != nil {
		return nil, nil, err
	}

	return m.view(&db), op, nil
}

// UpdateDatabaseDdl appends DDL statements to a database and returns the LRO.
func (m *Mock) UpdateDatabaseDdl(
	ctx context.Context, name string, statements []string,
) (*spdriver.Database, *spdriver.Operation, error) {
	return m.ApplyDatabaseDdl(ctx, name, spdriver.UpdateDdlConfig{Statements: statements})
}

// ApplyDatabaseDdl appends DDL statements under an optional operation id. The
// statements apply together or not at all.
func (m *Mock) ApplyDatabaseDdl(
	ctx context.Context, name string, cfg spdriver.UpdateDdlConfig,
) (*spdriver.Database, *spdriver.Operation, error) {
	if len(cfg.Statements) == 0 {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "statements are required")
	}

	if cfg.OperationID != "" && !operationIDPattern.MatchString(cfg.OperationID) {
		return nil, nil, cerrors.Newf(cerrors.InvalidArgument, "invalid operation_id %q", cfg.OperationID)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	db, ok := m.databases.Get(name)
	if !ok {
		return nil, nil, notFound("database", name)
	}

	if cfg.OperationID != "" {
		if _, err := m.ops.GetOperation(ctx, operationName(name, cfg.OperationID)); err == nil {
			return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "operation %q already exists", cfg.OperationID)
		}
	}

	db = cloneDatabase(&db)
	if err := applyDDL(&db, cfg.Statements); err != nil {
		return nil, nil, err
	}

	m.databases.Set(name, db)

	op, err := m.record(&spdriver.Operation{
		Type: spdriver.OpUpdateDdl, TargetName: name, Statements: slices.Clone(cfg.Statements),
	}, cfg.OperationID)
	if err != nil {
		return nil, nil, err
	}

	return m.view(&db), op, nil
}

// GetDatabaseDdl returns a database's accumulated DDL statements.
func (m *Mock) GetDatabaseDdl(_ context.Context, name string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	db, ok := m.databases.Get(name)
	if !ok {
		return nil, notFound("database", name)
	}

	return slices.Clone(db.DDL), nil
}

// DropDatabase deletes a database (synchronous). Its backups stay.
func (m *Mock) DropDatabase(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	db, ok := m.databases.Get(name)
	if !ok {
		return notFound("database", name)
	}

	if db.EnableDropProtection {
		return cerrors.Newf(cerrors.FailedPrecondition, "database %q has drop protection enabled", name)
	}

	m.databases.Delete(name)

	return nil
}

// ListDatabaseRoles returns the system roles and the roles the schema creates.
func (m *Mock) ListDatabaseRoles(_ context.Context, database string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	db, ok := m.databases.Get(database)
	if !ok {
		return nil, notFound("database", database)
	}

	return rolesFromDDL(db.DDL), nil
}
