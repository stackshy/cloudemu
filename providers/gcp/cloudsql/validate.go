package cloudsql

import (
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// initialSettingsVersion is the settings.settingsVersion a new instance reports.
const initialSettingsVersion int64 = 1

// maxInstanceNameLen is the Cloud SQL instance name length limit.
const maxInstanceNameLen = 98

var (
	// instanceNameRE: lowercase letters, digits and hyphens, starting with a
	// letter and not ending with a hyphen.
	instanceNameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

	// databaseVersionRE covers the Cloud SQL databaseVersion enum families:
	// MYSQL_5_6/5_7/8_0/8_4, POSTGRES_9_6..17 and SQLSERVER_<year>_<edition>.
	databaseVersionRE = regexp.MustCompile(
		`^(MYSQL_\d+_\d+|POSTGRES_\d+(_\d+)?|SQLSERVER_\d{4}_(STANDARD|ENTERPRISE|EXPRESS|WEB))$`)

	// tierRE covers the machine type families: shared-core, custom, the
	// predefined standard/highmem/highcpu/perf-optimized and legacy n1 shapes.
	tierRE = regexp.MustCompile(
		`^db-(f1-micro|g1-small|custom-\d+-\d+|(standard|highmem|highcpu)-\d+|perf-optimized-N-\d+|n1-(standard|highmem|highcpu)-\d+)$`)
)

func validDatabaseVersion(v string) bool { return databaseVersionRE.MatchString(v) }

func validTier(t string) bool { return tierRE.MatchString(t) }

// validateInstanceConfig applies Cloud SQL's insert-time field rules.
func validateInstanceConfig(cfg *rdsdriver.InstanceConfig) error {
	if len(cfg.ID) > maxInstanceNameLen || !instanceNameRE.MatchString(cfg.ID) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid request: Invalid instance name: %q. Use lowercase letters, numbers and hyphens, "+
				"starting with a letter and not ending with a hyphen (max %d characters).", cfg.ID, maxInstanceNameLen)
	}

	if !validDatabaseVersion(cfg.Engine) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid request: Invalid value for databaseVersion: %q.", cfg.Engine)
	}

	if cfg.InstanceClass != "" && !validTier(cfg.InstanceClass) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid request: Invalid Tier (%s) for (ENTERPRISE) Edition.", cfg.InstanceClass)
	}

	return nil
}
