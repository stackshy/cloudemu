package firestore

import (
	"cmp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// densityUnspecified is the unset value of an index's density.
const densityUnspecified = "DENSITY_UNSPECIFIED"

// checkEnum refuses a value an enum field does not have. An empty one is unset.
func checkEnum(field, v string) error {
	if v == "" {
		return nil
	}

	for _, name := range driver.FirestoreEnum(field) {
		if name == v {
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument, "invalid value %q for %q", v, field)
}

// fillDatabase checks the enum fields of a new database and gives the unset
// ones their default.
func fillDatabase(db *driver.FirestoreDatabase) error {
	for _, f := range []struct {
		field, def string
		v          *string
	}{
		{driver.FirestoreFieldType, driver.FirestoreTypeNative, &db.Type},
		{driver.FirestoreFieldConcurrency, driver.FirestoreConcurrencyOptimistic, &db.ConcurrencyMode},
		{driver.FirestoreFieldAppEngine, driver.FirestoreAppEngineDisabled, &db.AppEngineMode},
		{driver.FirestoreFieldPITR, driver.FirestorePITRDisabled, &db.PointInTimeRecovery},
		{driver.FirestoreFieldDeleteProtection, driver.FirestoreDeleteProtectionDisabled, &db.DeleteProtection},
	} {
		if err := checkEnum(f.field, *f.v); err != nil {
			return err
		}

		*f.v = cmp.Or(*f.v, f.def)
	}

	for _, f := range []struct{ field, v string }{
		{driver.FirestoreFieldRealtimeUpdates, db.RealtimeUpdates},
		{driver.FirestoreFieldDataAccess, db.FirestoreDataAccess},
		{driver.FirestoreFieldMongodbAccess, db.MongodbDataAccess},
	} {
		if err := checkEnum(f.field, f.v); err != nil {
			return err
		}
	}

	return nil
}

func checkDatabaseUpdate(u *driver.FirestoreDatabaseUpdate) error {
	if err := checkMask(u.Paths, databaseMaskFields, databaseMaskFixed); err != nil {
		return err
	}

	for _, f := range []struct {
		field string
		v     **string
	}{
		{driver.FirestoreFieldType, &u.Type},
		{driver.FirestoreFieldConcurrency, &u.ConcurrencyMode},
		{driver.FirestoreFieldAppEngine, &u.AppEngineMode},
		{driver.FirestoreFieldPITR, &u.PointInTimeRecovery},
		{driver.FirestoreFieldDeleteProtection, &u.DeleteProtection},
		{driver.FirestoreFieldRealtimeUpdates, &u.RealtimeUpdates},
		{driver.FirestoreFieldDataAccess, &u.FirestoreDataAccess},
		{driver.FirestoreFieldMongodbAccess, &u.MongodbDataAccess},
	} {
		// A field the mask leaves out does not change.
		if len(u.Paths) > 0 && !slices.Contains(u.Paths, f.field) {
			*f.v = nil
		}

		if *f.v == nil {
			continue
		}

		if err := checkEnum(f.field, **f.v); err != nil {
			return err
		}
	}

	return nil
}

// fillIndex checks the enum fields of a new index and gives the unset scopes
// their default.
func fillIndex(index *driver.FirestoreIndex) error {
	if err := checkEnum(driver.FirestoreFieldQueryScope, index.QueryScope); err != nil {
		return err
	}

	if err := checkEnum(driver.FirestoreFieldAPIScope, index.APIScope); err != nil {
		return err
	}

	if index.Density == densityUnspecified {
		index.Density = ""
	}

	if err := checkEnum(driver.FirestoreFieldDensity, index.Density); err != nil {
		return err
	}

	index.Density = cmp.Or(index.Density, driver.FirestoreDensitySparseAll)
	index.QueryScope = cmp.Or(index.QueryScope, driver.FirestoreScopeCollection)
	index.APIScope = cmp.Or(index.APIScope, driver.FirestoreScopeAnyAPI)

	if err := checkIndexFields(index.Fields); err != nil {
		return err
	}

	return checkCompositeFields(index)
}

func checkIndexFields(fields []driver.FirestoreIndexField) error {
	for i := range fields {
		if err := checkEnum(driver.FirestoreFieldOrder, fields[i].Order); err != nil {
			return err
		}

		if err := checkEnum(driver.FirestoreFieldArrayConfig, fields[i].ArrayConfig); err != nil {
			return err
		}

		if err := checkValueMode(i, &fields[i]); err != nil {
			return err
		}
	}

	return nil
}

// fillFieldIndexes checks the indexes of a field and gives the unset scopes
// their default. It changes the slice it gets.
func fillFieldIndexes(indexes []driver.FirestoreFieldIndex) error {
	for i := range indexes {
		if err := checkEnum(driver.FirestoreFieldQueryScope, indexes[i].QueryScope); err != nil {
			return err
		}

		indexes[i].QueryScope = cmp.Or(indexes[i].QueryScope, driver.FirestoreScopeCollection)

		if err := checkIndexFields(indexes[i].Fields); err != nil {
			return err
		}
	}

	return nil
}
