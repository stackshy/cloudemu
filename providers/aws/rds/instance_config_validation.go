package rds

import (
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// validEngines is the set of Engine values RDS accepts on CreateDBInstance,
// mirroring the documented enum. Neptune and DocumentDB share the RDS
// query-protocol wire in cloudemu, so their engine names are accepted here too.
// AWS rejects any other value with InvalidParameterValue.
var validEngines = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"aurora-mysql":          {},
	"aurora-postgresql":     {},
	"custom-oracle-ee":      {},
	"custom-oracle-ee-cdb":  {},
	"custom-oracle-se2":     {},
	"custom-oracle-se2-cdb": {},
	"custom-sqlserver-ee":   {},
	"custom-sqlserver-se":   {},
	"custom-sqlserver-web":  {},
	"custom-sqlserver-dev":  {},
	"db2-ae":                {},
	"db2-ce":                {},
	"db2-se":                {},
	"mariadb":               {},
	"mysql":                 {},
	"oracle-ee":             {},
	"oracle-ee-cdb":         {},
	"oracle-se2":            {},
	"oracle-se2-cdb":        {},
	"postgres":              {},
	"sqlserver-dev-ee":      {},
	"sqlserver-ee":          {},
	"sqlserver-se":          {},
	"sqlserver-ex":          {},
	"sqlserver-web":         {},
	engineNeptune:           {},
	engineDocDB:             {},
}

// instanceClassFamilies is a curated set of the DB instance-class families RDS
// offers (db.<family>.<size>). The full class enum is region- and
// engine-dependent, so, like the engine-default parameter tables, this is a
// representative set broad enough to accept real classes while rejecting a
// clearly bogus family. Aurora Serverless v2 uses the db.serverless class,
// handled separately.
var instanceClassFamilies = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"t2": {}, "t3": {}, "t4g": {},
	"m1": {}, "m3": {}, "m4": {}, "m5": {}, "m5d": {}, "m6g": {}, "m6gd": {},
	"m6i": {}, "m6id": {}, "m7g": {}, "m7i": {}, "m8g": {},
	"r3": {}, "r4": {}, "r5": {}, "r5b": {}, "r5d": {}, "r6g": {}, "r6gd": {},
	"r6i": {}, "r6id": {}, "r7g": {}, "r7i": {}, "r8g": {},
	"x1": {}, "x1e": {}, "x2g": {}, "x2idn": {}, "x2iedn": {}, "x2iezn": {},
	"z1d": {},
}

// instanceClassSizes is a curated set of the size suffixes RDS instance classes
// use. Combined with instanceClassFamilies it validates the db.<family>.<size>
// shape without hard-coding every region/engine-specific class.
var instanceClassSizes = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"micro": {}, "small": {}, "medium": {}, "large": {}, "xlarge": {},
	"2xlarge": {}, "4xlarge": {}, "6xlarge": {}, "8xlarge": {}, "9xlarge": {},
	"12xlarge": {}, "16xlarge": {}, "18xlarge": {}, "24xlarge": {}, "32xlarge": {},
	"48xlarge": {}, "metal": {},
}

// validateNewInstance checks the values of a CreateDBInstance call that need
// nothing but the call itself.
func validateNewInstance(cfg *rdsdriver.InstanceConfig) error {
	if err := validateInstanceIdentifier(cfg.ID); err != nil {
		return err
	}

	if err := validateEngine(cfg.Engine); err != nil {
		return err
	}

	if err := validateInstanceClass(cfg.InstanceClass); err != nil {
		return err
	}

	if err := validateBackupRetentionPeriod(cfg.BackupRetentionPeriod); err != nil {
		return err
	}

	// A cluster holds the password and the storage of its instances.
	if cfg.ClusterID != "" || isClusterEngine(cfg.Engine) {
		return nil
	}

	if err := validateMasterPassword(cfg.Engine, cfg.MasterUserPassword); err != nil {
		return err
	}

	return validateAllocatedStorage(cfg)
}

// isClusterEngine reports whether instances of the engine only exist in a cluster.
func isClusterEngine(engine string) bool {
	engine = strings.ToLower(engine)

	return strings.HasPrefix(engine, "aurora-") || engine == engineNeptune || engine == engineDocDB
}

const maxIdentifierLen = 63

// identifierPattern is a letter, then letters and digits with single hyphens between them.
var identifierPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*(-[A-Za-z0-9]+)*$`)

// validateInstanceIdentifier enforces the documented DBInstanceIdentifier format.
func validateInstanceIdentifier(id string) error {
	if len(id) <= maxIdentifierLen && identifierPattern.MatchString(id) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "The parameter DBInstanceIdentifier is not a valid identifier. "+
		"Identifiers must have at most %d characters, begin with a letter, contain only ASCII letters, digits, and hyphens, "+
		"and must not end with a hyphen or contain two consecutive hyphens.", maxIdentifierLen)
}

const minMasterPasswordLen = 8

// maxMasterPasswordLen returns the longest master password an engine takes, or
// 0 when there is no single limit: Oracle's depends on the engine version.
func maxMasterPasswordLen(engine string) int {
	const (
		mysqlMax    = 41
		postgresMax = 128
		db2Max      = 255
	)

	engine = strings.ToLower(engine)

	switch {
	case engine == "mysql", engine == "mariadb":
		return mysqlMax
	case engine == "postgres", strings.HasPrefix(engine, "sqlserver-"):
		return postgresMax
	case strings.HasPrefix(engine, "db2-"):
		return db2Max
	default:
		return 0
	}
}

// validateMasterPassword enforces the engine's password length. An empty
// password passes: a caller that lets RDS manage it sends none.
func validateMasterPassword(engine, password string) error {
	if password == "" {
		return nil
	}

	if len(password) < minMasterPasswordLen {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The parameter MasterUserPassword is not a valid password because it is shorter than %d characters.", minMasterPasswordLen)
	}

	if limit := maxMasterPasswordLen(engine); limit != 0 && len(password) > limit {
		return cerrors.Newf(cerrors.InvalidArgument,
			"The parameter MasterUserPassword is not a valid password because it is longer than %d characters.", limit)
	}

	return nil
}

// storageTypeGP3 is the newer of the two General Purpose storage types.
const storageTypeGP3 = "gp3"

// validateAllocatedStorage enforces the size limits of General Purpose storage.
// Other storage types have limits of their own and are not checked. An unset
// size or type passes on to its default.
func validateAllocatedStorage(cfg *rdsdriver.InstanceConfig) error {
	const (
		minGiB = 20
		maxGiB = 65536
	)

	storageType := strings.ToLower(cfg.StorageType)
	if storageType == "" {
		storageType = defaultStorageType
	}

	if storageType != "gp2" && storageType != storageTypeGP3 {
		return nil
	}

	if size := cfg.AllocatedStorage; size != 0 && (size < minGiB || size > maxGiB) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid storage size for engine name %s and storage type %s: %d", cfg.Engine, storageType, size)
	}

	return nil
}

// validateEngine rejects an Engine value outside the accepted enum, matching
// real RDS which fails CreateDBInstance with InvalidParameterValue.
func validateEngine(engine string) error {
	if _, ok := validEngines[strings.ToLower(engine)]; !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid DB engine: %s", engine)
	}

	return nil
}

// validateInstanceClass rejects a malformed or unknown DBInstanceClass. A class
// is db.<family>.<size> (or db.serverless for Aurora Serverless v2); an empty
// class defaults later and is not validated here. Real RDS rejects an invalid
// class with InvalidParameterValue.
func validateInstanceClass(class string) error {
	if class == "" {
		return nil
	}

	if class == "db.serverless" {
		return nil
	}

	if instanceClassIsValid(class) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "Invalid DB instance class: %s", class)
}

// instanceClassIsValid reports whether class is a db.<family>.<size> string
// whose family and size are both recognized.
func instanceClassIsValid(class string) bool {
	const classParts = 3

	parts := strings.Split(class, ".")
	if len(parts) != classParts || parts[0] != "db" {
		return false
	}

	if _, ok := instanceClassFamilies[parts[1]]; !ok {
		return false
	}

	_, ok := instanceClassSizes[parts[2]]

	return ok
}

const maxBackupRetentionPeriod = 35

// validateBackupRetentionPeriod enforces the documented RDS retention bounds
// (0..35 days). Real RDS rejects out-of-range values with InvalidParameterValue.
func validateBackupRetentionPeriod(days int) error {
	if days < 0 || days > maxBackupRetentionPeriod {
		return cerrors.Newf(cerrors.InvalidArgument,
			"BackupRetentionPeriod must be between 0 and %d", maxBackupRetentionPeriod)
	}

	return nil
}
