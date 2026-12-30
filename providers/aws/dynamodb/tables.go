package dynamodb

import (
	"cmp"
	"context"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

const (
	billingProvisioned   = "PROVISIONED"
	billingPayPerRequest = "PAY_PER_REQUEST"
	tableClassStandard   = "STANDARD"

	minTableNameLength = 3
	maxTableNameLength = 255
)

var tableNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

var (
	_ driver.TableValidator = (*Mock)(nil)
	_ driver.StreamFinder   = (*Mock)(nil)
)

// ValidateTableUpdate refuses what the UpdateTable API refuses about the
// capacity and the indexes, before anything changes.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (m *Mock) ValidateTableUpdate(_ context.Context, table string, u *driver.TableUpdate) error {
	if err := checkIndexAttributes(u); err != nil {
		return err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	td, exists := m.tables[table]

	mode := u.BillingMode
	if exists {
		mode = cmp.Or(mode, td.config.BillingMode, billingProvisioned)
	}

	// A request that names its mode is checked before the table is looked up.
	if mode != "" {
		if err := checkIndexCapacity(mode, u.Indexes); err != nil {
			return err
		}
	}

	if !exists {
		return cerrors.Newf(cerrors.NotFound, "table %s not found", table)
	}

	if u.BillingMode != "" || u.Throughput != nil {
		units := driver.Throughput{}
		if u.Throughput != nil {
			units = *u.Throughput
		}

		if err := checkNewThroughput(&td.config, u.BillingMode, units); err != nil {
			return err
		}
	}

	return checkIndexNames(&td.config, u.Indexes)
}

// FindStream returns the table whose enabled stream has streamArn.
func (m *Mock) FindStream(_ context.Context, streamArn string) (*driver.TableConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, td := range m.tables {
		if td.config.StreamEnabled && td.config.StreamArn == streamArn {
			return describedTable(&td.config), nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "stream %s not found", streamArn)
}

// describedTable is a copy of a table with what DynamoDB reports for the
// settings its request left out. The stored table stays as it was written.
func describedTable(stored *driver.TableConfig) *driver.TableConfig {
	cfg := *stored
	cfg.BillingMode = cmp.Or(cfg.BillingMode, billingProvisioned)
	cfg.TableClass = cmp.Or(cfg.TableClass, tableClassStandard)
	cfg.GSIs, cfg.LSIs = slices.Clone(cfg.GSIs), slices.Clone(cfg.LSIs)

	for i := range cfg.GSIs {
		cfg.GSIs[i].Projection = cmp.Or(cfg.GSIs[i].Projection, projectionAll)
	}

	for i := range cfg.LSIs {
		cfg.LSIs[i].Projection = cmp.Or(cfg.LSIs[i].Projection, projectionAll)
	}

	return &cfg
}

// ValidateTable refuses what the CreateTable API refuses. The portable
// CreateTable takes a table that states less.
//
//cloudemu:nointercept checks a request before the intercepted call; no AWS operation
func (*Mock) ValidateTable(_ context.Context, req *driver.TableRequest) error {
	if err := checkTableName(req.Table.Name); err != nil {
		return err
	}

	if err := checkKeyAttributes(req.KeyAttributes, req.Table.Attributes); err != nil {
		return err
	}

	mode := cmp.Or(req.Table.BillingMode, billingProvisioned)

	if err := checkThroughput(mode, driver.Throughput{Read: req.Table.ReadCapacityUnits, Write: req.Table.WriteCapacityUnits}); err != nil {
		return err
	}

	for _, units := range req.IndexThroughput {
		if err := checkThroughput(mode, units); err != nil {
			return err
		}
	}

	return nil
}

func checkTableName(name string) error {
	switch {
	case len(name) < minTableNameLength:
		return cerrors.Newf(cerrors.InvalidArgument,
			"1 validation error detected: Value '%s' at 'tableName' failed to satisfy constraint: "+
				"Member must have length greater than or equal to %d", name, minTableNameLength)
	case len(name) > maxTableNameLength:
		return cerrors.Newf(cerrors.InvalidArgument,
			"1 validation error detected: Value '%s' at 'tableName' failed to satisfy constraint: "+
				"Member must have length less than or equal to %d", name, maxTableNameLength)
	case !tableNamePattern.MatchString(name):
		return cerrors.Newf(cerrors.InvalidArgument,
			"1 validation error detected: Value '%s' at 'tableName' failed to satisfy constraint: "+
				"Member must satisfy regular expression pattern: [a-zA-Z0-9_.-]+", name)
	}

	return nil
}

// checkKeyAttributes makes the attribute definitions and the attributes of the
// key schemas the same set.
func checkKeyAttributes(keys []string, defs []driver.AttributeDef) error {
	for _, key := range keys {
		if key != "" && !defines(defs, key) {
			return errKeyNotDefined(key)
		}
	}

	for _, def := range defs {
		if !slices.Contains(keys, def.Name) {
			return cerrors.New(cerrors.InvalidArgument,
				"One or more parameter values were invalid: "+
					"Number of attributes in KeySchema does not exactly match number of attributes defined in AttributeDefinitions")
		}
	}

	return nil
}

// checkIndexAttributes makes an update define the keys of its new indexes.
func checkIndexAttributes(u *driver.TableUpdate) error {
	for i := range u.Indexes {
		index := u.Indexes[i].Create
		if index == nil {
			continue
		}

		for _, key := range []string{index.PartitionKey, index.SortKey} {
			if key != "" && !defines(u.Attributes, key) {
				return errKeyNotDefined(key)
			}
		}
	}

	return nil
}

func defines(defs []driver.AttributeDef, name string) bool {
	return slices.ContainsFunc(defs, func(d driver.AttributeDef) bool { return d.Name == name })
}

func errKeyNotDefined(key string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"One or more parameter values were invalid: "+
			"Some index key attributes are not defined in AttributeDefinitions. Missing attributes: %s", key)
}

// checkNewThroughput checks the capacity a table ends up with. The caller holds
// mu.
func checkNewThroughput(cfg *driver.TableConfig, mode string, units driver.Throughput) error {
	mode = cmp.Or(mode, cfg.BillingMode, billingProvisioned)

	// The old capacity must not hide units sent with a switch to on demand.
	if mode != billingPayPerRequest {
		units.Read = cmp.Or(units.Read, cfg.ReadCapacityUnits)
		units.Write = cmp.Or(units.Write, cfg.WriteCapacityUnits)
	}

	return checkThroughput(mode, units)
}

func checkIndexCapacity(mode string, updates []driver.IndexUpdate) error {
	for i := range updates {
		if updates[i].Create == nil {
			continue
		}

		if err := checkThroughput(mode, updates[i].Throughput); err != nil {
			return err
		}
	}

	return nil
}

// checkIndexNames follows the index names through the updates in order.
func checkIndexNames(cfg *driver.TableConfig, updates []driver.IndexUpdate) error {
	names := make(map[string]bool, len(cfg.GSIs))
	for i := range cfg.GSIs {
		names[cfg.GSIs[i].Name] = true
	}

	for i := range updates {
		switch update := &updates[i]; {
		case update.Create != nil:
			if err := checkNewIndex(update.Create.Name, names[update.Create.Name]); err != nil {
				return err
			}

			names[update.Create.Name] = true
		case update.Delete != "":
			if !names[update.Delete] {
				return errNoIndex(update.Delete)
			}

			delete(names, update.Delete)
		}
	}

	return nil
}

func checkNewIndex(name string, taken bool) error {
	if name == "" {
		return cerrors.New(cerrors.InvalidArgument, "index name must not be empty")
	}

	if taken {
		return cerrors.Newf(cerrors.AlreadyExists, "index %s already exists", name)
	}

	return nil
}

func errNoIndex(name string) error {
	return cerrors.Newf(cerrors.NotFound, "index %s not found", name)
}

// checkThroughput asks for both units of a provisioned table or index and for
// none on demand.
func checkThroughput(mode string, units driver.Throughput) error {
	switch {
	case mode == billingPayPerRequest && units == driver.Throughput{}:
		return nil
	case mode == billingPayPerRequest:
		return cerrors.New(cerrors.InvalidArgument,
			"One or more parameter values were invalid: "+
				"Neither ReadCapacityUnits nor WriteCapacityUnits can be specified when BillingMode is PAY_PER_REQUEST")
	case units == driver.Throughput{}:
		return cerrors.New(cerrors.InvalidArgument,
			"One or more parameter values were invalid: "+
				"ProvisionedThroughput must be specified when BillingMode is not PAY_PER_REQUEST")
	case units.Read < 1:
		return errCapacity(units.Read, "read")
	case units.Write < 1:
		return errCapacity(units.Write, "write")
	}

	return nil
}

func errCapacity(units int64, kind string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"1 validation error detected: Value '%d' at 'provisionedThroughput.%sCapacityUnits' "+
			"failed to satisfy constraint: Member must have value greater than or equal to 1", units, kind)
}
