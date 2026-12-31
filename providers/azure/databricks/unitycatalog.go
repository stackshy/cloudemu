package databricks

import (
	"bytes"
	"cmp"
	"context"
	"maps"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.UnityCatalogs = (*Mock)(nil)

const (
	defaultSchema    = "default"
	openIsolation    = "OPEN"
	inheritedSetting = "INHERIT"
	managedType      = "MANAGED"
	deltaFormat      = "DELTA"

	// Request fields an error names.
	fieldName    = "name"
	fieldCatalog = "catalog_name"
	fieldSchema  = "schema_name"
)

// checkNames reports the first value that is empty or has a character Unity
// Catalog does not allow in the name of a catalog, schema, table or volume.
// fields and values run in parallel.
func checkNames(fields []string, values ...string) error {
	for i, v := range values {
		if v == "" {
			return required(fields[i])
		}

		if strings.ContainsAny(v, "./ ") {
			return errors.Newf(errors.InvalidArgument, "%s '%s' is not a valid name: periods, spaces and slashes are not allowed", fields[i], v)
		}
	}

	return nil
}

// CreateCatalog creates a catalog and its default schema.
//
//nolint:gocritic // cfg matches the driver interface; copied once on entry.
func (m *Mock) CreateCatalog(ctx context.Context, workspaceID string, cfg driver.CatalogConfig) (*driver.Catalog, error) {
	if err := checkNames([]string{fieldName}, cfg.Name); err != nil {
		return nil, err
	}

	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if m.uc.catalogs.Has(ms.key(cfg.Name)) {
		return nil, exists("Catalog", cfg.Name)
	}

	cfg.Properties, cfg.Options = maps.Clone(cfg.Properties), maps.Clone(cfg.Options)
	c := &driver.Catalog{
		CatalogConfig: cfg, MetastoreID: string(ms), IsolationMode: openIsolation,
		PredictiveOptimization: inheritedSetting, Audit: m.newAudit(ctx),
	}
	m.uc.catalogs.Set(ms.key(cfg.Name), c)

	// The schemas of a shared or foreign catalog come from its source.
	if cfg.ShareName == "" && cfg.ConnectionName == "" {
		m.addSchema(ctx, ms, driver.SchemaConfig{Name: defaultSchema, CatalogName: cfg.Name, Comment: "Default schema (auto-created)"})
	}

	return cloneCatalog(c), nil
}

func cloneCatalog(c *driver.Catalog) *driver.Catalog {
	out := *c
	out.Properties, out.Options = maps.Clone(c.Properties), maps.Clone(c.Options)

	return &out
}

// GetCatalog returns a catalog by name.
func (m *Mock) GetCatalog(ctx context.Context, workspaceID, name string) (*driver.Catalog, error) {
	return read(ctx, m, workspaceID, m.uc.catalogs, "Catalog", name, cloneCatalog)
}

// read returns a copy of one object of the workspace's metastore.
func read[V any](
	ctx context.Context, m *Mock, workspaceID string, s *memstore.Store[*V], kind, name string, clone func(*V) *V,
) (*V, error) {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	v, ok := s.Get(ms.key(name))
	if !ok {
		return nil, missing(kind, name)
	}

	return clone(v), nil
}

// list returns a copy of the objects of the workspace's metastore whose name
// starts with prefix, in name order.
func list[V any](
	ctx context.Context, m *Mock, workspaceID string, s *memstore.Store[*V], prefix string, clone func(*V) *V,
) ([]V, error) {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []V{}

	rangeWorkspace(s, ms, func(name string, v *V) {
		if strings.HasPrefix(name, prefix) {
			out = append(out, *clone(v))
		}
	})

	return out, nil
}

// ListCatalogs lists the catalogs of the workspace's metastore.
func (m *Mock) ListCatalogs(ctx context.Context, workspaceID string) ([]driver.Catalog, error) {
	return list(ctx, m, workspaceID, m.uc.catalogs, "", cloneCatalog)
}

// UpdateCatalog changes a catalog. A new name moves everything in it.
func (m *Mock) UpdateCatalog(ctx context.Context, workspaceID, name string, upd driver.CatalogUpdate) (*driver.Catalog, error) {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	stored, ok := m.uc.catalogs.Get(ms.key(name))
	if !ok {
		return nil, missing("Catalog", name)
	}

	if err := checkRename("Catalog", upd.NewName, name, func(to string) bool { return m.uc.catalogs.Has(ms.key(to)) }); err != nil {
		return nil, err
	}

	c := cloneCatalog(stored)
	set(&c.Name, upd.NewName)
	set(&c.Comment, upd.Comment)
	set(&c.Owner, upd.Owner)
	set(&c.IsolationMode, upd.IsolationMode)
	set(&c.PredictiveOptimization, upd.PredictiveOptimization)
	c.Properties = updated(c.Properties, upd.Properties)
	c.Options = updated(c.Options, upd.Options)
	m.touch(ctx, &c.Audit)

	rekey(m.uc.catalogs, ms, name, c.Name, c)

	if c.Name != name {
		m.moveSchemas(ms, name, c.Name)
	}

	return cloneCatalog(c), nil
}

// checkRename checks a new name, which is nil or the old one if the object
// keeps its name.
func checkRename(kind string, to *string, from string, taken func(string) bool) error {
	if to == nil || *to == from {
		return nil
	}

	if err := checkNames([]string{"new_name"}, *to); err != nil {
		return err
	}

	if taken(*to) {
		return exists(kind, *to)
	}

	return nil
}

// moveSchemas moves the schemas of a catalog to its new name.
func (m *Mock) moveSchemas(ms workspaceKey, from, to string) {
	schemas := listWorkspace(m.uc.schemas, ms)
	for i := range schemas {
		s := &schemas[i]
		if s.CatalogName != from {
			continue
		}

		old := s.FullName()
		s.CatalogName = to
		rekey(m.uc.schemas, ms, old, s.FullName(), s)
		m.moveSchemaObjects(ms, old, s)
	}
}

// moveSchemaObjects moves the tables and volumes of a schema to its new name.
func (m *Mock) moveSchemaObjects(ms workspaceKey, from string, to *driver.Schema) {
	tables := listWorkspace(m.uc.tables, ms)
	for i := range tables {
		t := &tables[i]
		if old := t.FullName(); strings.HasPrefix(old, from+".") {
			t.CatalogName, t.SchemaName = to.CatalogName, to.Name
			rekey(m.uc.tables, ms, old, t.FullName(), t)
		}
	}

	volumes := listWorkspace(m.uc.volumes, ms)
	for i := range volumes {
		v := &volumes[i]
		if old := v.FullName(); strings.HasPrefix(old, from+".") {
			v.CatalogName, v.SchemaName = to.CatalogName, to.Name
			rekey(m.uc.volumes, ms, old, v.FullName(), v)
		}
	}
}

// DeleteCatalog deletes a catalog, with force also everything in it.
func (m *Mock) DeleteCatalog(ctx context.Context, workspaceID, name string, force bool) error {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.uc.catalogs.Has(ms.key(name)) {
		return missing("Catalog", name)
	}

	if !force && holds(m.uc.schemas, ms.key(name)+".") {
		return notEmpty("Catalog", name)
	}

	m.uc.catalogs.Delete(ms.key(name))
	deletePrefix(m.uc.schemas, ms.key(name)+".")
	deletePrefix(m.uc.tables, ms.key(name)+".")
	deletePrefix(m.uc.volumes, ms.key(name)+".")

	return nil
}

// CreateSchema creates a schema in a catalog.
func (m *Mock) CreateSchema(ctx context.Context, workspaceID string, cfg driver.SchemaConfig) (*driver.Schema, error) {
	if err := checkNames([]string{fieldName, fieldCatalog}, cfg.Name, cfg.CatalogName); err != nil {
		return nil, err
	}

	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if !m.uc.catalogs.Has(ms.key(cfg.CatalogName)) {
		return nil, missing("Catalog", cfg.CatalogName)
	}

	if full := cfg.CatalogName + "." + cfg.Name; m.uc.schemas.Has(ms.key(full)) {
		return nil, exists("Schema", full)
	}

	return cloneSchema(m.addSchema(ctx, ms, cfg)), nil
}

func (m *Mock) addSchema(ctx context.Context, ms workspaceKey, cfg driver.SchemaConfig) *driver.Schema {
	cfg.Properties = maps.Clone(cfg.Properties)
	s := &driver.Schema{
		SchemaConfig: cfg, ID: idgen.UUID(), MetastoreID: string(ms),
		PredictiveOptimization: inheritedSetting, Audit: m.newAudit(ctx),
	}
	m.uc.schemas.Set(ms.key(s.FullName()), s)

	return s
}

func cloneSchema(s *driver.Schema) *driver.Schema {
	out := *s
	out.Properties = maps.Clone(s.Properties)

	return &out
}

// GetSchema returns a schema by "catalog.schema".
func (m *Mock) GetSchema(ctx context.Context, workspaceID, fullName string) (*driver.Schema, error) {
	return read(ctx, m, workspaceID, m.uc.schemas, "Schema", fullName, cloneSchema)
}

// ListSchemas lists the schemas of a catalog, or all for "".
func (m *Mock) ListSchemas(ctx context.Context, workspaceID, catalog string) ([]driver.Schema, error) {
	return list(ctx, m, workspaceID, m.uc.schemas, within(catalog, ""), cloneSchema)
}

// within returns the prefix of the full names in a catalog and schema; an empty
// catalog is any.
func within(catalog, schema string) string {
	switch {
	case catalog == "":
		return ""
	case schema == "":
		return catalog + "."
	default:
		return catalog + "." + schema + "."
	}
}

// UpdateSchema changes a schema. A new name moves everything in it.
func (m *Mock) UpdateSchema(ctx context.Context, workspaceID, fullName string, upd driver.SchemaUpdate) (*driver.Schema, error) {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	stored, ok := m.uc.schemas.Get(ms.key(fullName))
	if !ok {
		return nil, missing("Schema", fullName)
	}

	if err := checkRename("Schema", upd.NewName, stored.Name, func(to string) bool {
		return m.uc.schemas.Has(ms.key(stored.CatalogName + "." + to))
	}); err != nil {
		return nil, err
	}

	s := cloneSchema(stored)
	set(&s.Name, upd.NewName)
	set(&s.Comment, upd.Comment)
	set(&s.Owner, upd.Owner)
	set(&s.PredictiveOptimization, upd.PredictiveOptimization)
	s.Properties = updated(s.Properties, upd.Properties)
	m.touch(ctx, &s.Audit)

	rekey(m.uc.schemas, ms, fullName, s.FullName(), s)

	if s.FullName() != fullName {
		m.moveSchemaObjects(ms, fullName, s)
	}

	return cloneSchema(s), nil
}

// DeleteSchema deletes a schema, with force also everything in it.
func (m *Mock) DeleteSchema(ctx context.Context, workspaceID, fullName string, force bool) error {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.uc.schemas.Has(ms.key(fullName)) {
		return missing("Schema", fullName)
	}

	objects := ms.key(fullName) + "."
	if !force && (holds(m.uc.tables, objects) || holds(m.uc.volumes, objects)) {
		return notEmpty("Schema", fullName)
	}

	m.uc.schemas.Delete(ms.key(fullName))
	deletePrefix(m.uc.tables, objects)
	deletePrefix(m.uc.volumes, objects)

	return nil
}

// CreateTable creates a table in a schema.
//
//nolint:gocritic // cfg matches the driver interface; copied once on entry.
func (m *Mock) CreateTable(ctx context.Context, workspaceID string, cfg driver.TableConfig) (*driver.Table, error) {
	if err := checkNames([]string{fieldName, fieldCatalog, fieldSchema}, cfg.Name, cfg.CatalogName, cfg.SchemaName); err != nil {
		return nil, err
	}

	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	if schema := cfg.CatalogName + "." + cfg.SchemaName; !m.uc.schemas.Has(ms.key(schema)) {
		return nil, missing("Schema", schema)
	}

	cfg.TableType, cfg.DataSourceFormat = cmp.Or(cfg.TableType, managedType), cmp.Or(cfg.DataSourceFormat, deltaFormat)
	t := cloneTable(&driver.Table{TableConfig: cfg, ID: idgen.UUID(), MetastoreID: string(ms), Audit: m.newAudit(ctx)})

	if !m.uc.tables.SetIfAbsent(ms.key(t.FullName()), t) {
		return nil, exists("Table", t.FullName())
	}

	return cloneTable(t), nil
}

func cloneTable(t *driver.Table) *driver.Table {
	out := *t
	out.Properties, out.Columns = maps.Clone(t.Properties), bytes.Clone(t.Columns)

	return &out
}

// GetTable returns a table by "catalog.schema.table".
func (m *Mock) GetTable(ctx context.Context, workspaceID, fullName string) (*driver.Table, error) {
	return read(ctx, m, workspaceID, m.uc.tables, "Table", fullName, cloneTable)
}

// ListTables lists the tables of a catalog and schema; "" is any.
func (m *Mock) ListTables(ctx context.Context, workspaceID, catalog, schema string) ([]driver.Table, error) {
	return list(ctx, m, workspaceID, m.uc.tables, within(catalog, schema), cloneTable)
}

// DeleteTable deletes a table.
func (m *Mock) DeleteTable(ctx context.Context, workspaceID, fullName string) error {
	return remove(ctx, m, workspaceID, m.uc.tables, "Table", fullName)
}

// remove deletes one object of the workspace's metastore.
func remove[V any](ctx context.Context, m *Mock, workspaceID string, s *memstore.Store[V], kind, name string) error {
	ms, done, err := m.openMetastore(ctx, workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !s.Delete(ms.key(name)) {
		return missing(kind, name)
	}

	return nil
}
